package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
	"golang.org/x/crypto/ssh"
	"pairshell/internal/pairing"
	"pairshell/internal/server"
	"pairshell/internal/session"
	"pairshell/internal/sshbridge"
)

func TestDiagnosticModeNegotiation(t *testing.T) {
	for _, mode := range []string{"tailcat", "webrtc", "webrtc-direct", "turn-udp", "turn-tcp", "turn-tls"} {
		for _, requester := range []int{0, 1} {
			local := hello{DiagnosticVersion: 1, DiagnosticMode: "auto"}
			peer := local
			if requester == 0 {
				local.DiagnosticMode = mode
			} else {
				peer.DiagnosticMode = mode
			}
			got, err := negotiateDiagnosticMode(local, peer)
			if err != nil || got != mode {
				t.Fatalf("%s requested by %d: %q %v", mode, requester, got, err)
			}
		}
	}
	for _, tt := range []struct {
		local, peer hello
	}{
		{hello{DiagnosticVersion: 1, DiagnosticMode: "tailcat"}, hello{}},
		{hello{}, hello{DiagnosticVersion: 1, DiagnosticMode: "turn-udp"}},
		{hello{DiagnosticVersion: 1, DiagnosticMode: "webrtc"}, hello{DiagnosticVersion: 1, DiagnosticMode: "tailcat"}},
		{hello{DiagnosticVersion: 1}, hello{DiagnosticVersion: 1, DiagnosticMode: "unsupported"}},
	} {
		if _, err := negotiateDiagnosticMode(tt.local, tt.peer); err == nil {
			t.Fatalf("unsupported/conflicting peer accepted: %+v %+v", tt.local, tt.peer)
		}
	}
	if mode, err := negotiateDiagnosticMode(hello{DiagnosticVersion: 1}, hello{}); err != nil || mode != "auto" {
		t.Fatalf("ordinary legacy sessions no longer work: %q %v", mode, err)
	}
}

func TestTransportDiagnosticsAreScopedToSessionContext(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "webrtc")
	ctxA, err := WithTransportDiagnostics(context.Background(), "tailcat", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctxB, err := WithTransportDiagnostics(context.Background(), "turn-tcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b, normal := &coordinator{}, &coordinator{}, &coordinator{}
	a.captureDiagnostics(ctxA)
	b.captureDiagnostics(ctxB)
	normal.captureDiagnostics(context.Background())
	if a.diagnosticMode() != "tailcat" || b.diagnosticMode() != "turn-tcp" || normal.diagnosticMode() != "auto" || os.Getenv("PAIRSHELL_TRANSPORT") != "webrtc" {
		t.Fatal("session diagnostic mode leaked into another session or environment")
	}
	if _, err := WithTransportDiagnostics(context.Background(), "unexpected", nil); err == nil {
		t.Fatal("invalid mode accepted")
	}
}

func TestDiagnosticTURNFiltersExactTransportWithoutCredentialsLeak(t *testing.T) {
	urls := []string{"turn:relay.test:3478", "turn:relay.test:3478?transport=udp", "turn:relay.test:3478?transport=tcp", "turns:relay.test:5349", "turns:relay.test:5349?transport=tcp", "turns:relay.test:5349?transport=udp", "stun:relay.test:3478"}
	servers := []webrtc.ICEServer{{URLs: urls, Username: "user", Credential: "secret"}, {URLs: urls}}
	for _, tt := range []struct {
		mode string
		want []string
	}{{"turn-udp", urls[:2]}, {"turn-tcp", urls[2:3]}, {"turn-tls", urls[3:5]}} {
		got := diagnosticTURN(servers, tt.mode)
		if len(got) != 1 || !reflect.DeepEqual(got[0].URLs, tt.want) || got[0].Username != "user" || got[0].Credential != "secret" {
			t.Fatalf("%s wrong filter: %+v", tt.mode, got)
		}
	}
	if !reflect.DeepEqual(servers[0].URLs, urls) {
		t.Fatal("filter mutated original ICE configuration")
	}
	var event ConnectionEvent
	ctx, _ := WithTransportDiagnostics(context.Background(), "turn-tcp", func(e ConnectionEvent) { event = e })
	c := &coordinator{}
	c.captureDiagnostics(ctx)
	c.recordConnection("failure", "webrtc", "TURN setup failed", errors.New("opaque secret descriptor turn://username:password@relay"))
	if strings.Contains(event.Error, "password") || strings.Contains(event.Error, "descriptor") || event.At.IsZero() || event.Mode != "turn-tcp" {
		t.Fatalf("event leaked backend secrets or missed metadata: %+v", event)
	}
}

func diagnosticPairSSH(t *testing.T, mode string, config server.Config, wantError bool, inspect func(*Merchant, []ConnectionEvent)) {
	t.Helper()
	config.CreateToken = "deploy"
	srv := httptest.NewTLSServer(server.New(config))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var mu sync.Mutex
	var events []ConnectionEvent
	merchantCtx, err := WithTransportDiagnostics(ctx, mode, func(e ConnectionEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := Create(merchantCtx, srv.URL, "deploy", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		// The customer did not request a mode. Its authenticated hello must
		// accept the merchant's diagnostic selection without process env edits.
		done <- ServeCustomer(ctx, m.Invite.URL(), srv.Client(), handler{}, func(tr pairing.Transcript, _ string) (*session.Gate, error) {
			g := session.New(tr.SessionID, "merchant", time.Unix(tr.Expires, 0))
			return g, g.Consent(session.Capabilities{Terminal: true, Tasks: true}, false)
		})
	}()
	client, err := m.Connect(merchantCtx, func(pairing.Transcript, string) error { return nil })
	if wantError {
		if err == nil {
			client.Close()
			t.Fatal("strict diagnostic test silently selected another backend")
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		s, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		out, err := s.Output("diagnostic")
		if err != nil || string(out) != "remote:diagnostic" {
			t.Fatalf("SSH over selected diagnostic path: %q %v", out, err)
		}
		s.Close()
		defer client.Close()
	}
	mu.Lock()
	snapshot := append([]ConnectionEvent(nil), events...)
	mu.Unlock()
	inspect(m, snapshot)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("customer diagnostic session did not stop")
	}
}

func TestDiagnosticDirectModeNegotiatesAndCarriesSSH(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "tailcat")
	diagnosticPairSSH(t, "webrtc-direct", server.Config{}, false, func(m *Merchant, events []ConnectionEvent) {
		if m.c.useTailcat || m.c.transportMode != "webrtc-direct" {
			t.Fatalf("diagnostic selection ignored: %q", m.c.transportMode)
		}
		stages := map[string]bool{}
		for _, e := range events {
			stages[e.Stage] = true
		}
		for _, stage := range []string{"pairing", "verified", "consent", "transport.webrtc.start", "transport.webrtc.connected"} {
			if !stages[stage] {
				t.Fatalf("missing connection phase %s: %+v", stage, events)
			}
		}
		if stages["transport.tailcat.start"] {
			t.Fatal("direct-only diagnostic attempted tailcat")
		}
	})
}

func TestDiagnosticTailcatFailureDoesNotFallback(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "webrtc")
	maps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`invalid JSON`)) }))
	defer maps.Close()
	t.Setenv("PAIRSHELL_DERP_MAP_URL", maps.URL)
	diagnosticPairSSH(t, "tailcat", server.Config{}, true, func(m *Merchant, events []ConnectionEvent) {
		if !m.c.useTailcat || m.c.transportMode != "tailcat" {
			t.Fatal("forced tailcat mode did not override default backend")
		}
		for _, e := range events {
			if e.Stage == "fallback.start" || e.Backend == "webrtc" {
				t.Fatal("strict tailcat mode silently attempted WebRTC")
			}
		}
	})
}

func TestDiagnosticMissingTURNConfigurationFailsClearly(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "webrtc")
	diagnosticPairSSH(t, "turn-tls", server.Config{}, true, func(m *Merchant, events []ConnectionEvent) {
		if m.c.transportMode != "turn-tls" {
			t.Fatal("TURN TLS mode was not negotiated")
		}
		if len(events) == 0 || events[len(events)-1].Stage != "failure" {
			t.Fatalf("missing final diagnostic failure: %+v", events)
		}
	})
}

func TestDiagnosticTURNUDPReportsRelayAndCarriesSSH(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "webrtc")
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	const secret = "diagnostic-turn-secret"
	relay, err := turn.NewServer(turn.ServerConfig{Realm: "diagnostics.test", AuthHandler: turn.LongTermTURNRESTAuthHandler(secret, nil), PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: listener, RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP("127.0.0.1"), Address: "127.0.0.1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	diagnosticPairSSH(t, "turn-udp", server.Config{TURNSecret: secret, TURNURLs: []string{"turn:" + listener.LocalAddr().String() + "?transport=udp"}}, false, func(m *Merchant, _ []ConnectionEvent) {
		deadline := time.Now().Add(3 * time.Second)
		for m.RouteStatus().Selected == "connecting" || m.RouteStatus().Selected == "" {
			if time.Now().After(deadline) {
				t.Fatal("no measured relay status")
			}
			time.Sleep(20 * time.Millisecond)
		}
		status := m.RouteStatus()
		if status.Selected != "relay" || status.Direct.Available || !status.Relay.Available {
			t.Fatalf("forced relay was mislabeled as direct: %+v", status)
		}
	})
}

func TestDiagnosticDirectRejectsMalformedAuthenticatedCandidateOffers(t *testing.T) {
	for _, offers := range [][]candidateDescription{
		{},
		{{Kind: "direct"}, {Kind: "relay"}},
		{{Kind: "relay"}},
		{{Kind: "direct"}, {Kind: "relay"}, {Kind: "direct"}},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/turn" {
				t.Errorf("invalid candidate bundle caused signaling: %s", r.URL.Path)
			}
			w.Write([]byte(`{}`))
		}))
		secret := []byte("candidate-diagnostic-test-secret")
		payload, _ := json.Marshal(offers)
		signal := pairing.Signal{Version: 1, SessionID: "diagnostic", Role: "merchant", Epoch: 1, Sequence: 1, Type: "candidate-offers", Payload: payload}
		mac, _ := pairing.SignSignal(secret, signal)
		c := &coordinator{base: srv.URL, id: signal.SessionID, role: "customer", client: srv.Client(), secret: secret, transportMode: "webrtc-direct", auth: pairing.SignalAuthenticator{Secret: secret, SessionID: signal.SessionID, PeerRole: "merchant", Epoch: 1}, queue: []envelope{{Signal: signal, MAC: mac}}}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, _, err := c.candidatePaths(ctx, func() { t.Error("malformed offer started a route") })
		cancel()
		srv.Close()
		if err == nil {
			t.Fatalf("forced direct accepted malformed candidate bundle: %+v", offers)
		}
	}
}

func TestDiagnosticCustomerRecordsPinnedSSHHandshakeFailure(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "webrtc")
	srv := httptest.NewTLSServer(server.New(server.Config{CreateToken: "deploy"}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var events []ConnectionEvent
	customerCtx, err := WithTransportDiagnostics(ctx, "auto", func(event ConnectionEvent) { events = append(events, event) })
	if err != nil {
		t.Fatal(err)
	}
	m, err := Create(ctx, srv.URL, "deploy", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- ServeCustomer(customerCtx, m.Invite.URL(), srv.Client(), handler{}, func(tr pairing.Transcript, _ string) (*session.Gate, error) {
			g := session.New(tr.SessionID, "merchant", time.Unix(tr.Expires, 0))
			return g, g.Consent(session.Capabilities{Terminal: true, Tasks: true}, false)
		})
	}()
	conn, _, host, err := m.ConnectStream(ctx, func(pairing.Transcript, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongSigner, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	client, err := sshbridge.Client(conn, m.Invite.SessionID, wrongSigner, host)
	if err == nil {
		client.Close()
		t.Fatal("SSH accepted an identity different from authenticated pairing")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("customer did not reject pinned SSH identity mismatch")
		}
	case <-ctx.Done():
		t.Fatal("pinned SSH handshake did not terminate")
	}
	connected := false
	for _, event := range events {
		connected = connected || event.Stage == "transport.webrtc.connected"
	}
	if !connected || len(events) == 0 || events[len(events)-1].Stage != "failure" {
		t.Fatalf("SSH handshake failure after transport readiness was not recorded: %+v", events)
	}
}
