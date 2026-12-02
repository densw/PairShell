package remote

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"golang.org/x/crypto/ssh"
	"pairshell/internal/pairing"
	"pairshell/internal/server"
	"pairshell/internal/session"
)

func TestLiveProbeSignalIsIndependentBoundedAndCancelled(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	left, right := newLiveProbeSignal(a), newLiveProbeSignal(b)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	sent := make(chan error, 1)
	go func() { sent <- left.Send(ctx, "descriptor", map[string]int{"port": 23}) }()
	var got map[string]int
	if err := right.Receive(ctx, "descriptor", &got); err != nil || got["port"] != 23 {
		t.Fatalf("signal %v %v", got, err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if err := left.Send(ctx, "large", bytes.Repeat([]byte{'x'}, maxLiveProbeSignal)); err == nil {
		t.Fatal("oversize signal accepted")
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if _, err := right.next(stopped); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation %v", err)
	}
}

func TestLiveProbeAdmissionRejectsUnknownVersionModeAndDuplicates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &coordinator{}
	admit := c.liveProbeAdmission(ctx)
	for _, data := range [][]byte{nil, ssh.Marshal(liveProbeHeader{2, "tailcat"}), ssh.Marshal(liveProbeHeader{1, "auto"}), bytes.Repeat([]byte{'x'}, 129)} {
		if _, ok := admit(ctx, data); ok {
			t.Fatal("invalid probe admitted")
		}
	}
	if _, ok := admit(ctx, ssh.Marshal(liveProbeHeader{1, "tailcat"})); !ok {
		t.Fatal("valid probe rejected")
	}
	if _, ok := admit(ctx, ssh.Marshal(liveProbeHeader{1, "tailcat"})); ok {
		t.Fatal("duplicate probe admitted")
	}
	cancel()
	if _, ok := admit(ctx, ssh.Marshal(liveProbeHeader{1, "easytier"})); ok {
		t.Fatal("cancelled session admitted probe")
	}
}

func TestLiveProbeAdmissionCancelsPendingSetupWhenSSHCloses(t *testing.T) {
	parent := context.Background()
	sshContext, stopSSH := context.WithCancel(context.Background())
	defer stopSSH()
	c := &coordinator{id: "pending", role: "customer", secret: bytes.Repeat([]byte{1}, 32)}
	run, ok := c.liveProbeAdmission(parent)(sshContext, ssh.Marshal(liveProbeHeader{1, "tailcat"}))
	if !ok {
		t.Fatal("probe not admitted")
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	done := make(chan struct{})
	go func() { run(b); close(done) }()
	// Customer is waiting for the merchant descriptor; no competing signal reader.
	stopSSH()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSH close did not cancel pending transport setup")
	}
	if parent.Err() != nil {
		t.Fatal("probe canceled parent business context")
	}
}

func TestLiveProbesRunConcurrentlyWithoutChangingBusinessTransport(t *testing.T) {
	testLiveProbesConcurrently(t, "")
}

func TestLiveProbesWithRealEasyTierCore(t *testing.T) {
	core := os.Getenv("PAIRSHELL_TEST_EASYTIER_CORE")
	if core == "" {
		t.Skip("set PAIRSHELL_TEST_EASYTIER_CORE for real Core over authenticated probe SSH")
	}
	testLiveProbesConcurrently(t, core)
}

func testLiveProbesConcurrently(t *testing.T, core string) {
	t.Helper()
	t.Setenv("PAIRSHELL_TRANSPORT", "webrtc")
	if core == "" {
		t.Setenv("PAIRSHELL_EASYTIER_CORE", t.TempDir()+"/missing-core")
	} else {
		abs, err := filepath.Abs(core)
		if err != nil {
			t.Fatal(err)
		}
		reservation, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		endpoint := reservation.Addr().String()
		reservation.Close()
		relayCtx, stopRelay := context.WithCancel(context.Background())
		defer stopRelay()
		cmd := exec.CommandContext(relayCtx, abs, "--network-name", "pairshell-local-test-relay", "--ipv4", "10.199.0.254", "--listeners", "tcp://"+endpoint, "--no-tun=true", "--bind-device=false", "--disable-upnp=true", "--rpc-portal", "127.0.0.1:0", "--stun-servers", "--stun-servers-v6")
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { stopRelay(); _ = cmd.Wait() }()
		deadline := time.Now().Add(5 * time.Second)
		for {
			conn, err := net.DialTimeout("tcp", endpoint, 100*time.Millisecond)
			if err == nil {
				conn.Close()
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("local EasyTier relay did not become ready")
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Setenv("PAIRSHELL_EASYTIER_CORE", abs)
		t.Setenv("PAIRSHELL_EASYTIER_PEERS", "tcp://"+endpoint)
	}
	mapURL, _ := localDERPMap(t)
	t.Setenv("PAIRSHELL_DERP_MAP_URL", mapURL)
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	generator := &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP("127.0.0.1"), Address: "127.0.0.1"}
	relay, err := turn.NewServer(turn.ServerConfig{Realm: "live-probe.test", AuthHandler: turn.LongTermTURNRESTAuthHandler("probe-relay-secret", nil), PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: udp, RelayAddressGenerator: generator}}, ListenerConfigs: []turn.ListenerConfig{{Listener: tcp, RelayAddressGenerator: generator}}})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	srv := httptest.NewTLSServer(server.New(server.Config{CreateToken: "probe", RoomTTL: time.Minute, TURNSecret: "probe-relay-secret", TURNURLs: []string{"turn:" + udp.LocalAddr().String() + "?transport=udp", "turn:" + tcp.Addr().String() + "?transport=tcp"}}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	var mu sync.Mutex
	states := map[string]string{}
	connected := map[string]bool{}
	observed, _ := WithTransportDiagnostics(ctx, "webrtc-direct", func(e ConnectionEvent) {
		if e.Stage != "probe.state" && e.Stage != "probe.sample" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		mode, _ := e.Details["probe_mode"].(string)
		state, _ := e.Details["state"].(string)
		states[mode] = state
		if state == "connected" {
			connected[mode] = true
		}
	})
	m, err := Create(observed, srv.URL, "probe", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- ServeCustomer(ctx, m.Invite.URL(), srv.Client(), handler{}, func(tr pairing.Transcript, _ string) (*session.Gate, error) {
			g := session.New(tr.SessionID, "merchant", time.Unix(tr.Expires, 0))
			return g, g.Consent(session.Capabilities{Terminal: true, Tasks: true}, false)
		})
	}()
	client, err := m.Connect(observed, func(pairing.Transcript, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	deadline := time.Now().Add(15 * time.Second)
	for {
		mu.Lock()
		easyReady := states["easytier"] == "unavailable"
		if core != "" {
			easyReady = connected["easytier"]
		}
		ready := len(states) == len(liveProbeModes) && connected["webrtc-direct"] && connected["tailcat"] && connected["turn-udp"] && connected["turn-tcp"] && states["turn-tls"] == "unavailable" && easyReady
		snapshot := fmt.Sprint(states)
		mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("parallel probes not ready: %s", snapshot)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m.c.useTailcat || m.c.transportMode != "webrtc-direct" {
		t.Fatal("probe changed business transport")
	}
	ch, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	out, err := ch.Output("probe-independent")
	ch.Close()
	if err != nil || string(out) != "remote:probe-independent" {
		t.Fatalf("business SSH affected: %q %v", out, err)
	}
	client.Close() // Keep the caller context alive: closing SSH itself must reclaim tests.
	deadline = time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		stopped := states["webrtc-direct"] == "stopped" && states["tailcat"] == "stopped" && states["turn-udp"] == "stopped" && states["turn-tcp"] == "stopped"
		if core != "" {
			stopped = stopped && states["easytier"] == "stopped"
		}
		snapshot := fmt.Sprint(states)
		mu.Unlock()
		if stopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("SSH close left probes alive: %s", snapshot)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("customer probe cleanup blocked business exit")
	}
}

func TestLiveProbeEchoRejectsOversizeAndClosesOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	done := make(chan error, 1)
	go func() { done <- serveLiveProbeEcho(ctx, b) }()
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], maxLiveProbeFrame+1)
	if _, err := a.Write(size[:]); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("oversize echo accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("oversize did not stop")
	}
	c, d := net.Pipe()
	defer c.Close()
	defer d.Close()
	go func() { done <- serveLiveProbeEcho(ctx, d) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("echo ignored cancellation")
	}
}

func TestLiveProbeEchoVerifiesBoundedPayload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go serveLiveProbeEcho(ctx, b)
	payload := bytes.Repeat([]byte{'x'}, 64)
	if err := liveProbeExchange(a, payload); err != nil {
		t.Fatal(err)
	}
	if err := liveProbeExchange(a, bytes.Repeat([]byte{'x'}, maxLiveProbeFrame+1)); err == nil {
		t.Fatal("oversize exchange accepted")
	}
	cancel()
	a.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := a.Read(make([]byte, 1)); err != io.EOF && !errors.Is(err, net.ErrClosed) {
		t.Fatalf("echo not closed %v", err)
	}
}

func TestLiveProbeBulkAllowsReliableTransferBeyondSmallProbeDeadline(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		var header [4]byte
		if _, err := io.ReadFull(server, header[:]); err != nil {
			done <- err
			return
		}
		payload := make([]byte, maxLiveProbeFrame)
		if _, err := io.ReadFull(server, payload); err != nil {
			done <- err
			return
		}
		// Production UDP relay measurements include >7-second reliable bulk
		// echoes even when small RTT probes succeed. Exercise that distinction.
		time.Sleep(6 * time.Second)
		_, err := server.Write(payload)
		done <- err
	}()
	if err := liveProbeExchange(client, bytes.Repeat([]byte{'p'}, maxLiveProbeFrame)); err != nil {
		t.Fatalf("established but slow bulk transfer rejected: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
