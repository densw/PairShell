package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pairshell/internal/pairing"
	"pairshell/internal/server"
)

func telemetryPair(t *testing.T) (*Merchant, *coordinator, ed25519.PrivateKey, *atomic.Int32) {
	t.Helper()
	rooms := server.New(server.Config{CreateToken: "deploy"})
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); rooms.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	m, err := Create(context.Background(), srv.URL, "deploy", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := base64.RawURLEncoding.EncodeToString(m.Invite.Join)
	if err := rooms.Claim(m.Invite.SessionID, token, base64.RawURLEncoding.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	peer := &coordinator{base: srv.URL, id: m.Invite.SessionID, role: "customer", token: token, secret: m.Invite.Secret, client: srv.Client(), auth: pairing.SignalAuthenticator{Secret: m.Invite.Secret, SessionID: m.Invite.SessionID, PeerRole: "merchant", Epoch: 1}}
	return m, peer, private, &requests
}

func TestNetworkTelemetryCapabilityRequiresBothObservers(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "no local observer", true: "both observers"}[enabled], func(t *testing.T) {
			m, peer, private, _ := telemetryPair(t)
			if enabled {
				m.c.diagnostics = &transportDiagnostics{mode: "auto", record: func(ConnectionEvent) {}}
			}
			peer.diagnostics = &transportDiagnostics{mode: "auto", record: func(ConnectionEvent) {}}
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := peer.handshake(ctx, m.Invite, private); done <- err }()
			if _, err := m.c.handshake(ctx, m.Invite, m.key); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if m.c.peerNetworkTelemetry != enabled || peer.peerNetworkTelemetry != enabled {
				t.Fatal("telemetry negotiated without both observers")
			}
		})
	}
}

func TestNetworkEventsAreEncryptedAndBoundToSession(t *testing.T) {
	c := &coordinator{id: "session", secret: bytes.Repeat([]byte{1}, 32), role: "merchant", auth: pairing.SignalAuthenticator{PeerRole: "customer"}}
	events := []ConnectionEvent{{At: time.Now().UTC(), Stage: "network.netcheck", Backend: "network", Mode: "auto", Role: "forged", Message: "UDP probe", Details: map[string]any{"public_endpoint": "203.0.113.7:12345", "session_id": "forged"}}}
	encrypted, err := c.sealNetworkEvents(events)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encrypted, []byte("203.0.113.7")) {
		t.Fatal("network address sent in plaintext")
	}
	decoded, err := c.openNetworkEvents(encrypted)
	if err != nil {
		t.Fatal(err)
	}
	if decoded[0].Role != "customer" || !decoded[0].Peer || decoded[0].Details["session_id"] != "session" {
		t.Fatal("remote source or session was trusted")
	}
	for _, bad := range []*coordinator{{id: "wrong", secret: c.secret}, {id: c.id, secret: bytes.Repeat([]byte{2}, 32)}} {
		if _, err := bad.openNetworkEvents(encrypted); err == nil {
			t.Fatal("wrong binding accepted")
		}
	}
	encrypted[len(encrypted)-1] ^= 1
	if _, err := c.openNetworkEvents(encrypted); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	if _, err := c.openNetworkEvents(nil); err == nil {
		t.Fatal("truncated ciphertext accepted")
	}
}

func TestNetworkDetailsAndQueueBounds(t *testing.T) {
	var events []ConnectionEvent
	c := &coordinator{id: "session", role: "merchant", diagnostics: &transportDiagnostics{mode: "auto", record: func(event ConnectionEvent) {
		events = append(events, event)
		event.Details["endpoint"] = "observer mutation"
	}}}
	details := map[string]any{"endpoint": "203.0.113.1:3456"}
	for range maxNetworkEvents + 5 {
		c.recordNetworkEvent("network.endpoint", "endpoint found", details)
	}
	details["endpoint"] = "caller mutation"
	if len(c.networkEvents.items) != maxNetworkEvents || len(events) != maxNetworkEvents+5 {
		t.Fatal("queue or observer bounds wrong")
	}
	batch := c.popNetworkEvents()
	if len(batch) != maxNetworkBatch || batch[0].Details["endpoint"] != "203.0.113.1:3456" || batch[0].Details["outgoing_events_dropped"] != 5 {
		t.Fatal("queue aliases details or dropped count missing")
	}
	for _, bad := range []map[string]any{{"private_key": "secret"}, {"nested": map[string]any{"credential": "secret"}}, {"huge": string(bytes.Repeat([]byte{'x'}, 5000))}} {
		c.recordNetworkEvent("network.endpoint", "bad", bad)
	}
	c.recordNetworkEvent("terminal.output", "wrong stage", nil)
	if len(events) != maxNetworkEvents+5 {
		t.Fatal("unsafe details or stage recorded")
	}
	for _, event := range events {
		if event.Role != "merchant" || event.Peer {
			t.Fatal("wrong local source")
		}
	}
}

func TestNetworkDiagnosticExchangeBothDirections(t *testing.T) {
	m, peer, _, _ := telemetryPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	merchantEvents := make(chan ConnectionEvent, 32)
	customerEvents := make(chan ConnectionEvent, 32)
	m.c.diagnostics = &transportDiagnostics{mode: "auto", record: func(event ConnectionEvent) { merchantEvents <- event }}
	peer.diagnostics = &transportDiagnostics{mode: "auto", record: func(event ConnectionEvent) { customerEvents <- event }}
	m.c.peerNetworkTelemetry, peer.peerNetworkTelemetry = true, true
	m.c.recordNetworkEvent("network.netcheck", "merchant UDP report", map[string]any{"udp_reachable": true})
	peer.recordNetworkEvent("network.endpoint", "customer endpoint report", map[string]any{"public_endpoint": "203.0.113.5:4567"})
	m.c.startDiagnosticExchange(ctx)
	peer.startDiagnosticExchange(ctx)
	for _, tt := range []struct {
		events <-chan ConnectionEvent
		role   string
	}{{merchantEvents, "customer"}, {customerEvents, "merchant"}} {
		deadline := time.After(6 * time.Second)
		found := false
		for !found {
			select {
			case event := <-tt.events:
				if event.Peer {
					if event.Role != tt.role || event.Details["session_id"] != m.Invite.SessionID {
						t.Fatal("wrong imported event source")
					}
					found = true
				}
			case <-deadline:
				t.Fatal("both-end telemetry did not arrive")
			}
		}
	}
	// Imported events are not added to the local outgoing queue.
	time.Sleep(50 * time.Millisecond)
	m.c.networkEvents.mu.Lock()
	merchantPending := len(m.c.networkEvents.items)
	m.c.networkEvents.mu.Unlock()
	peer.networkEvents.mu.Lock()
	customerPending := len(peer.networkEvents.items)
	peer.networkEvents.mu.Unlock()
	if merchantPending != 0 || customerPending != 0 {
		t.Fatal("peer events recursively queued")
	}
}

func TestNetworkExchangeDisabledAndCanceledDoNotPoll(t *testing.T) {
	m, _, _, requests := telemetryPair(t)
	var events []ConnectionEvent
	m.c.diagnostics = &transportDiagnostics{mode: "auto", record: func(event ConnectionEvent) { events = append(events, event) }}
	before := requests.Load()
	m.c.startDiagnosticExchange(context.Background())
	if requests.Load() != before || len(events) != 1 || events[0].Stage != "network.exchange.disabled" {
		t.Fatal("unsupported peer did not disable exchange explicitly")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.c.peerNetworkTelemetry = true
	m.c.startDiagnosticExchange(ctx)
	time.Sleep(50 * time.Millisecond)
	if requests.Load() != before {
		t.Fatal("canceled telemetry contacted coordinator")
	}
}

func TestMalformedPeerDiagnosticsStopOnlyTelemetry(t *testing.T) {
	m, peer, _, _ := telemetryPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failure := make(chan ConnectionEvent, 1)
	m.c.peerNetworkTelemetry = true
	m.c.diagnostics = &transportDiagnostics{mode: "auto", record: func(event ConnectionEvent) {
		if event.Stage == "network.exchange.failure" {
			failure <- event
		}
	}}
	if err := peer.send(ctx, "network-diagnostics", []byte("not encrypted")); err != nil {
		t.Fatal(err)
	}
	m.c.startDiagnosticExchange(ctx)
	select {
	case <-failure:
	case <-time.After(5 * time.Second):
		t.Fatal("malformed peer diagnostics not reported")
	}
	if ctx.Err() != nil || m.c.failureRecorded {
		t.Fatal("telemetry failure canceled connection authority")
	}
}

func TestNetworkExchangeRejectsForgedSignalMAC(t *testing.T) {
	secret := bytes.Repeat([]byte{3}, 32)
	payload, _ := json.Marshal([]byte("ciphertext"))
	signal := pairing.Signal{Version: 1, SessionID: "session", Role: "customer", Epoch: 1, Sequence: 1, Type: "network-diagnostics", Payload: payload}
	mac, _ := pairing.SignSignal(secret, signal)
	mac[0] ^= 1
	var mu sync.Mutex
	var events []ConnectionEvent
	c := &coordinator{id: "session", secret: secret, role: "merchant", peerNetworkTelemetry: true, auth: pairing.SignalAuthenticator{Secret: secret, SessionID: "session", PeerRole: "customer", Epoch: 1}, queue: []envelope{{Signal: signal, MAC: mac}}, diagnostics: &transportDiagnostics{mode: "auto", record: func(event ConnectionEvent) { mu.Lock(); events = append(events, event); mu.Unlock() }}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.startDiagnosticExchange(ctx)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		count := len(events)
		mu.Unlock()
		if count > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0].Stage != "network.exchange.failure" || events[0].Peer {
		t.Fatalf("forged signal imported: %+v", events)
	}
}

func TestNetworkRecorderDoesNotBlockLoggingAndDrainsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	var count atomic.Int32
	var dropped atomic.Int32
	c := &coordinator{id: "session", role: "merchant", diagnostics: &transportDiagnostics{mode: "auto", record: func(event ConnectionEvent) {
		if count.Add(1) == 1 {
			close(entered)
			<-release
		}
		if event.Stage == "network.observation.truncated" {
			dropped.Add(int32(event.Details["dropped_events"].(int)))
		}
	}}}
	c.startNetworkEventRecorder(ctx)
	c.recordNetworkEvent("network.endpoint", "first", nil)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("local recorder did not start")
	}
	start := time.Now()
	for range maxLocalNetworkEvents + 5 {
		c.recordNetworkEvent("network.endpoint", "burst", nil)
	}
	if time.Since(start) > time.Second {
		t.Fatal("source logging waited for blocked observer")
	}
	cancel()
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.networkEvents.mu.Lock()
		stopped := c.networkEvents.localStopped
		pending := len(c.networkEvents.local)
		c.networkEvents.mu.Unlock()
		if stopped && pending == 0 && count.Load() == maxLocalNetworkEvents+2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if count.Load() != maxLocalNetworkEvents+2 || dropped.Load() != 5 {
		t.Fatalf("bounded drain count=%d dropped=%d", count.Load(), dropped.Load())
	}
	c.recordNetworkEvent("network.endpoint", "late event", nil)
	if count.Load() != maxLocalNetworkEvents+2 {
		t.Fatal("local worker revived after cancellation")
	}
}
