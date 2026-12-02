package remote

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/netcheck"
	"tailscale.com/types/key"
	"tailscale.com/types/opt"
)

type forbiddenNetworkStringer struct{}

func TestDiscoveryLogDoesNotCallRelayRepliesUDP(t *testing.T) {
	stage, details := translateNetworkLog("[v1] magicsock: disco: %v->%v (%v, %v) sent %v len %v\n", []any{"key", "key", "key", "derp-2", "ping tx=opaque", 90})
	if stage != "network.discovery.relay_ping" || details["probe_path"] != "relay" {
		t.Fatalf("DERP ping mislabeled: %s %+v", stage, details)
	}
	stage, _ = translateNetworkLog("[v1] magicsock: disco: %v<-%v (%v, %v)  got pong tx=%x latency=%v pktlen=%v pong.src=%v%v", []any{"key", "key", "key", forbiddenNetworkStringer{}, []byte{1}, time.Millisecond, 90, forbiddenNetworkStringer{}, forbiddenNetworkStringer{}})
	if stage != "network.discovery.pong" {
		t.Fatalf("opaque reply path was assumed UDP: %s", stage)
	}
}

func (forbiddenNetworkStringer) String() string { panic("raw network argument was rendered") }

func networkObservationCoordinator(role string, events chan<- ConnectionEvent) *coordinator {
	return &coordinator{id: "observation-test", role: role, diagnostics: &transportDiagnostics{mode: "auto", record: func(event ConnectionEvent) { events <- event }}}
}

func TestNetworkObservationPreservesUnknownFlags(t *testing.T) {
	details := netcheckDetails(&netcheck.Report{UDP: true, IPv4: true, MappingVariesByDestIP: opt.False, GlobalV4: netip.MustParseAddrPort("198.51.100.3:1234")})
	if details["mapping_varies_by_dest_ip"] != false || details["upnp"] != nil || details["pmp"] != nil || details["pcp"] != nil {
		t.Fatalf("unknown NAT flags were converted into failures: %+v", details)
	}
	if details["independent_socket"] != true || details["global_v4"] != "198.51.100.3:1234" || details["global_v6"] != nil {
		t.Fatalf("netcheck evidence is incomplete: %+v", details)
	}
}

func TestNetworkLoggerRedactsArgumentsAndBoundsVolume(t *testing.T) {
	events := make(chan ConnectionEvent, 256)
	c := networkObservationCoordinator("merchant", events)
	log := c.networkLogger()
	log("NetworkMap: %v", forbiddenNetworkStringer{})
	log("private key: %v", forbiddenNetworkStringer{})
	log("magicsock: endpoints changed: %s", forbiddenNetworkStringer{})
	log("magicsock: disco: node %v %v now using %v mtu=%v tx=%x", forbiddenNetworkStringer{}, "secret-node-key", forbiddenNetworkStringer{}, 1280, []byte("secret-tx"))
	log("[v1] magicsock: disco: %v->%v (%v, %v) sent %v len %v\n", "secret-a", "secret-b", "secret-c", "derp-2", "ping tx=secret-d", 90)
	for i := 0; i < 200; i++ {
		log("tailcat: endpoint advertisement sent: count=%d", 3)
	}
	close(events)
	count, advertisements := 0, 0
	for event := range events {
		count++
		encoded, _ := json.Marshal(event)
		if strings.Contains(string(encoded), "secret-") || strings.Contains(string(encoded), "NetworkMap") {
			t.Fatalf("raw identifier leaked: %s", encoded)
		}
		if event.Stage == "network.discovery.call_me_maybe" {
			advertisements++
			if event.Details["endpoint_count"] != float64(3) || event.Details["send_accepted"] != true {
				t.Fatalf("safe advertisement count missing: %+v", event)
			}
		}
	}
	if count > 65 || advertisements != 8 {
		t.Fatalf("network logger was unbounded or lost its category limit: total=%d advertisements=%d", count, advertisements)
	}
}

func TestNetworkProbeDoesNotClaimActualDataPath(t *testing.T) {
	details := probeNetworkDetails(&ipnstate.PingResult{Endpoint: "198.51.100.4:9876", LatencySeconds: .015}, nil)
	if details["probe_path"] != "direct" || details["actual_path_confirmed"] != false || details["probe_first_response"] != true || details["rtt_ms"] != float64(15) {
		t.Fatalf("probe response mislabeled as data-plane evidence: %+v", details)
	}
	peer, other := key.NewNode().Public(), key.NewNode().Public()
	status := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		peer: {Relay: "test"}, other: {CurAddr: "198.51.100.5:1234"},
	}}
	details = serverNetworkDetails(status, peer)
	if details["selected"] != "relay" || details["cur_addr"] != nil {
		t.Fatalf("unrelated peer was treated as pinned direct peer: %+v", details)
	}
	status.Peer[peer].CurAddr = "198.51.100.6:1234"
	details = serverNetworkDetails(status, peer)
	if details["selected"] != "direct" || details["path_evidence"] != "server_status" {
		t.Fatalf("relay registration hid actual selected direct path: %+v", details)
	}
}

func TestNetworkObservationNetcheckLocalSTUN(t *testing.T) {
	mapURL, _ := localDERPMap(t)
	t.Setenv("PAIRSHELL_DERP_MAP_URL", mapURL)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	events := make(chan ConnectionEvent, 64)
	c := networkObservationCoordinator("customer", events)
	started := time.Now()
	c.startNetworkDiagnostics(ctx)
	if time.Since(started) > 100*time.Millisecond {
		t.Fatal("netcheck blocked connection setup")
	}
	for {
		select {
		case event := <-events:
			if event.Stage == "network.netcheck.failure" {
				t.Fatalf("local STUN observation failed: %+v", event)
			}
			if event.Stage == "network.netcheck.result" {
				if event.Details["udp"] != true || event.Details["ipv4"] != true || event.Details["independent_socket"] != true {
					t.Fatalf("real UDP STUN results missing: %+v", event)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("local STUN observation did not finish")
		}
	}
}

func TestNetworkObservationCancellationAndNoObserver(t *testing.T) {
	called := make(chan struct{}, 2)
	var requests atomic.Int32
	maps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		called <- struct{}{}
		<-r.Context().Done()
	}))
	defer maps.Close()
	t.Setenv("PAIRSHELL_DERP_MAP_URL", maps.URL)
	(&coordinator{}).startNetworkDiagnostics(context.Background())
	if requests.Load() != 0 {
		t.Fatal("ordinary session without observer performed a network probe")
	}
	events := make(chan ConnectionEvent, 32)
	c := networkObservationCoordinator("merchant", events)
	ctx, cancel := context.WithCancel(context.Background())
	c.startNetworkDiagnostics(ctx)
	select {
	case <-called:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("netcheck did not start")
	}
	cancel()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-events:
			if event.Stage == "network.netcheck.failure" {
				if event.Details["error_code"] != "cancelled" {
					t.Fatalf("cancellation leaked raw HTTP error or lost reason: %+v", event)
				}
				return
			}
		case <-deadline:
			t.Fatal("network probe ignored cancellation")
		}
	}
}

func TestNetworkObservationRealTailcatDiscoveryAndPinnedStatus(t *testing.T) {
	mapURL, _ := localDERPMap(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	events := make(chan ConnectionEvent, 256)
	c := networkObservationCoordinator("customer", events)
	private := key.NewNode()
	server := &tailcat.Server{DERPMapURL: mapURL, EnableDiscoveryDebug: true, Logf: c.networkLogger(), AllowClient: func(peer key.NodePublic) bool { return peer == private.Public() }}
	defer server.Close()
	listener, err := server.Listen(ctx, "tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client := &tailcat.Client{Server: server.TailcatAddr(), Key: private, DERPMapURL: mapURL, EnableDiscoveryDebug: true, Logf: func(string, ...any) {}}
	defer client.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, _ := listener.(tailcat.ContextListener).AcceptContext(ctx)
		accepted <- conn
	}()
	stream, err := client.DialTCPPort(ctx, uint16(listener.Addr().(*net.TCPAddr).Port))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	peer := <-accepted
	if peer == nil {
		t.Fatal("local tailcat TCP accept failed")
	}
	defer peer.Close()
	for {
		result, err := client.DiscoPing(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if result.Endpoint != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	monitor, stopMonitor := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() { c.monitorTailcatServer(monitor, server, private.Public()); close(stopped) }()
	observedStatus, advertised, received := false, false, false
	for !observedStatus || !advertised || !received {
		select {
		case event := <-events:
			if event.Stage == "network.path.status" && event.Details["selected"] == "direct" {
				observedStatus = true
			}
			if event.Stage == "network.discovery.call_me_maybe" {
				advertised = advertised || event.Details["direction"] == "sent"
				received = received || event.Details["direction"] == "received"
			}
		case <-ctx.Done():
			stopMonitor()
			t.Fatalf("missing real discovery/status observations: status=%v advertised=%v received=%v", observedStatus, advertised, received)
		}
	}
	stopMonitor()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("status monitor ignored cancellation")
	}
}
