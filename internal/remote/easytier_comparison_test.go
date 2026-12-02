package remote

// This opt-in local spike measures the existing backend without changing its
// defaults. It uses only loopback coordination, DERP/STUN and a synthetic SSH
// handler; no command is passed to an operating-system shell.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"sort"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"pairshell/internal/pairing"
	"pairshell/internal/server"
	"pairshell/internal/session"
	"tailscale.com/types/key"
)

type comparisonHandler struct{ handler }

func (comparisonHandler) Run(cmd string, _ io.Reader, out, _ io.Writer) (int, error) {
	if cmd == "payload" {
		_, err := out.Write(bytes.Repeat([]byte{'x'}, 1<<20))
		return 0, err
	}
	_, err := io.WriteString(out, "pong")
	return 0, err
}

func TestTailcatRawComparison(t *testing.T) {
	if os.Getenv("PAIRSHELL_RUN_TRANSPORT_SPIKE") != "1" {
		t.Skip("opt-in isolated transport measurement")
	}
	if os.Getenv("PAIRSHELL_COMPARISON_RELAY") == "1" {
		tailcatRawComparison(t, "relay")
		return
	}
	t.Run("direct", func(t *testing.T) { tailcatRawComparison(t, "direct") })
	t.Run("relay", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestTailcatRawComparison$", "-test.v", "-test.timeout=45s")
		cmd.Env = append(os.Environ(), "PAIRSHELL_COMPARISON_RELAY=1", "TS_DEBUG_ALWAYS_USE_DERP=true")
		out, err := cmd.CombinedOutput()
		t.Log(string(out))
		if err != nil {
			t.Fatal(err)
		}
	})
}

func tailcatRawComparison(t *testing.T, wantRoute string) {
	t.Helper()
	mapURL, _ := localDERPMap(t)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	private := key.NewNode()
	server := &tailcat.Server{DERPMapURL: mapURL, Logf: func(string, ...any) {}, AllowClient: func(k key.NodePublic) bool { return k == private.Public() }}
	defer server.Close()
	started := time.Now()
	ln, err := server.Listen(ctx, "tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	echoDone := make(chan error, 1)
	go func() {
		conn, err := ln.(tailcat.ContextListener).AcceptContext(ctx)
		if err != nil {
			echoDone <- err
			return
		}
		defer conn.Close()
		_, err = io.Copy(conn, conn)
		echoDone <- err
	}()
	client := &tailcat.Client{Server: server.TailcatAddr(), Key: private, DERPMapURL: mapURL, Logf: func(string, ...any) {}}
	defer client.Close()
	conn, err := client.DialTCPPort(ctx, uint16(ln.Addr().(*net.TCPAddr).Port))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	setupMS := float64(time.Since(started).Microseconds()) / 1000
	for {
		probeCtx, stop := context.WithTimeout(ctx, time.Second)
		result, err := client.DiscoPing(probeCtx)
		stop()
		if err == nil && ((wantRoute == "direct" && result.Endpoint != "") || (wantRoute == "relay" && result.Endpoint == "" && result.DERPRegionID != 0)) {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("route %s not established: %v", wantRoute, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	routeMS := float64(time.Since(started).Microseconds()) / 1000
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	echo := func(payload []byte) {
		t.Helper()
		if n, err := conn.Write(payload); err != nil || n != len(payload) {
			t.Fatalf("write %d/%d: %v", n, len(payload), err)
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("echo mismatch: %v", err)
		}
	}
	rtts := make([]float64, 0, 20)
	batchStarted := time.Now()
	for range 20 {
		begin := time.Now()
		echo(bytes.Repeat([]byte{'x'}, 64))
		rtts = append(rtts, float64(time.Since(begin).Microseconds())/1000)
	}
	batchAverageMS := time.Since(batchStarted).Seconds() * 1000 / 20
	sort.Float64s(rtts)
	begin := time.Now()
	for range 64 {
		echo(bytes.Repeat([]byte{'y'}, 16<<10))
	}
	transferSeconds := time.Since(begin).Seconds()
	begin = time.Now()
	conn.Close()
	client.Close()
	ln.Close()
	server.Close()
	select {
	case <-echoDone:
	case <-time.After(3 * time.Second):
		t.Fatal("echo handler remained after local backend cleanup")
	}
	cleanupMS := float64(time.Since(begin).Microseconds()) / 1000
	if conn, err := ln.Accept(); err == nil {
		conn.Close()
		t.Fatal("listener accepted after backend cleanup")
	}
	metrics, _ := json.Marshal(map[string]any{
		"backend": "tailcat", "topology": "loopback", "route": wantRoute,
		"setup_ms": setupMS, "route_ready_ms": routeMS,
		"echo_64b_roundtrip_p50_ms": (rtts[9] + rtts[10]) / 2,
		"echo_64b_batch_average_ms": batchAverageMS,
		"payload_bytes":             1 << 20, "echo_mib_per_second": 1 / transferSeconds,
		"cleanup_ms": cleanupMS, "listener_closed": true, "echo_handler_stopped": true,
	})
	t.Log("TAILCAT_RAW_METRIC " + string(metrics))
}

func TestTailcatComparison(t *testing.T) {
	if os.Getenv("PAIRSHELL_RUN_TRANSPORT_SPIKE") != "1" {
		t.Skip("opt-in isolated transport measurement")
	}
	if os.Getenv("PAIRSHELL_COMPARISON_RELAY") == "1" {
		tailcatComparison(t, "relay")
		return
	}
	t.Run("direct", func(t *testing.T) { tailcatComparison(t, "direct") })
	t.Run("relay", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestTailcatComparison$", "-test.v", "-test.timeout=45s")
		cmd.Env = append(os.Environ(), "PAIRSHELL_COMPARISON_RELAY=1", "TS_DEBUG_ALWAYS_USE_DERP=true")
		out, err := cmd.CombinedOutput()
		t.Log(string(out))
		if err != nil {
			t.Fatal(err)
		}
	})
}

func tailcatComparison(t *testing.T, wantRoute string) {
	t.Helper()
	t.Setenv("PAIRSHELL_TRANSPORT", "tailcat")
	mapURL, _ := localDERPMap(t)
	t.Setenv("PAIRSHELL_DERP_MAP_URL", mapURL)
	srv := httptest.NewTLSServer(server.New(server.Config{CreateToken: "spike", RoomTTL: time.Minute}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	started := time.Now()
	m, err := Create(ctx, srv.URL, "spike", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	codes := make(chan string, 1)
	gates := make(chan *session.Gate, 1)
	go func() {
		done <- ServeCustomer(ctx, m.Invite.URL(), srv.Client(), comparisonHandler{}, func(tr pairing.Transcript, code string) (*session.Gate, error) {
			gate := session.New(tr.SessionID, "merchant", time.Unix(tr.Expires, 0))
			err := gate.Consent(session.Capabilities{Terminal: true, Tasks: true}, false)
			codes <- code
			gates <- gate
			return gate, err
		})
	}()
	client, err := m.Connect(ctx, func(_ pairing.Transcript, code string) error {
		select {
		case peer := <-codes:
			if !pairing.MatchVerificationCode(code, peer) {
				return errors.New("verification mismatch")
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	setupMS := float64(time.Since(started).Microseconds()) / 1000
	deadline := time.Now().Add(12 * time.Second)
	for m.RouteStatus().Selected != wantRoute {
		if time.Now().After(deadline) {
			t.Fatalf("route %s not reached: %+v", wantRoute, m.RouteStatus())
		}
		time.Sleep(20 * time.Millisecond)
	}
	routeMS := float64(time.Since(started).Microseconds()) / 1000
	rtts := make([]float64, 0, 10)
	for range 10 {
		begin := time.Now()
		s, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		out, err := s.Output("ping")
		s.Close()
		if err != nil || string(out) != "pong" {
			t.Fatalf("synthetic SSH reply: %q %v", out, err)
		}
		rtts = append(rtts, float64(time.Since(begin).Microseconds())/1000)
	}
	sort.Float64s(rtts)
	begin := time.Now()
	s, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Output("payload")
	s.Close()
	transferSeconds := time.Since(begin).Seconds()
	if err != nil || !bytes.Equal(out, bytes.Repeat([]byte{'x'}, 1<<20)) {
		t.Fatalf("1 MiB SSH payload: bytes=%d error=%v", len(out), err)
	}
	gate := <-gates
	begin = time.Now()
	gate.End()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("customer failed to return after active revocation")
	}
	waited := make(chan error, 1)
	go func() { waited <- client.Wait() }()
	remoteRevocationObserved := false
	select {
	case <-waited:
		remoteRevocationObserved = true
	case <-time.After(3 * time.Second):
		t.Log("remote revocation did not close merchant SSH within 3 seconds; measuring explicit local cancellation separately")
	}
	revocationMS := float64(time.Since(begin).Microseconds()) / 1000
	begin = time.Now()
	cancel()
	if !remoteRevocationObserved {
		select {
		case <-waited:
		case <-time.After(3 * time.Second):
			t.Fatal("merchant SSH did not close after explicit local cancellation")
		}
	}
	cleanupMS := float64(time.Since(begin).Microseconds()) / 1000
	if next, err := client.NewSession(); err == nil {
		next.Close()
		t.Fatal("SSH channel accepted after revocation")
	}
	metrics, _ := json.Marshal(map[string]any{
		"backend": "tailcat", "topology": "loopback", "route": wantRoute,
		"setup_ms": setupMS, "route_ready_ms": routeMS,
		"ssh_roundtrip_median_ms": (rtts[4] + rtts[5]) / 2,
		"payload_bytes":           len(out), "payload_mib_per_second": 1 / transferSeconds,
		"remote_revocation_observed_within_3s": remoteRevocationObserved,
		"remote_revocation_wait_ms":            revocationMS,
		"local_cancel_cleanup_ms":              cleanupMS, "post_cancel_channel_rejected": true,
	})
	t.Log("TAILCAT_METRIC " + string(metrics))
}
