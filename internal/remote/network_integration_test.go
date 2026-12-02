package remote

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"pairshell/internal/pairing"
	"pairshell/internal/server"
	"pairshell/internal/session"
)

// Exercise the real transport, pinned SSH and post-setup encrypted telemetry
// together, so diagnostic signals cannot accidentally consume setup messages.
func TestBothEndpointNetworkEvidenceAlongsideTailcatSSH(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "tailcat")
	mapURL, _ := localDERPMap(t)
	t.Setenv("PAIRSHELL_DERP_MAP_URL", mapURL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var mu sync.Mutex
	var merchantEvents, customerEvents []ConnectionEvent
	merchantCtx, _ := WithTransportDiagnostics(ctx, "tailcat", func(event ConnectionEvent) {
		mu.Lock()
		merchantEvents = append(merchantEvents, event)
		mu.Unlock()
	})
	customerCtx, _ := WithTransportDiagnostics(ctx, "auto", func(event ConnectionEvent) {
		mu.Lock()
		customerEvents = append(customerEvents, event)
		mu.Unlock()
	})
	srv := httptest.NewTLSServer(server.New(server.Config{CreateToken: "deploy"}))
	defer srv.Close()
	m, err := Create(merchantCtx, srv.URL, "deploy", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- ServeCustomer(customerCtx, m.Invite.URL(), srv.Client(), handler{}, func(tr pairing.Transcript, _ string) (*session.Gate, error) {
			gate := session.New(tr.SessionID, "merchant", time.Unix(tr.Expires, 0))
			return gate, gate.Consent(session.Capabilities{Terminal: true, Tasks: true}, false)
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("customer did not stop")
		}
	})
	client, err := m.Connect(merchantCtx, func(pairing.Transcript, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	execute := func(command string) {
		t.Helper()
		shell, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		defer shell.Close()
		out, err := shell.Output(command)
		if err != nil || string(out) != "remote:"+command {
			t.Fatalf("SSH %q: %q %v", command, out, err)
		}
	}
	execute("before-network-evidence")
	deadline := time.Now().Add(20 * time.Second)
	for {
		mu.Lock()
		merchantPeer, customerPeer, actualPath := false, false, false
		for _, event := range merchantEvents {
			if event.Peer && event.Role == "customer" && event.Stage == "network.netcheck.result" {
				merchantPeer = true
			}
			if event.Peer && event.Role == "customer" && event.Stage == "network.path.status" && event.Details["path_evidence"] == "server_status" {
				actualPath = true
			}
		}
		for _, event := range customerEvents {
			if event.Peer && event.Role == "merchant" && event.Stage == "network.netcheck.result" {
				customerPeer = true
			}
		}
		mu.Unlock()
		if merchantPeer && customerPeer && actualPath {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing authenticated evidence: merchantPeer=%v customerPeer=%v actualPath=%v", merchantPeer, customerPeer, actualPath)
		}
		time.Sleep(50 * time.Millisecond)
	}
	execute("after-network-evidence")
}
