package easytier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"pairshell/internal/securefile"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfigExposesOnlyDedicatedLoopbackPort(t *testing.T) {
	config := renderConfig("merchant", descriptor{Network: strings.Repeat("a", 32), Key: strings.Repeat("b", 64), Port: 4321}, []string{"udp://relay.example:11010"}, 1234, "")
	for _, want := range []string{"no_tun = true", "bind_device = false", "disable_upnp = true", "enable_exit_node = false", "accept_dns = false", `relay_network_whitelist = ""`, "disable_relay_data = true", `bind_addr = "127.0.0.1:1234"`, `dst_addr = "10.199.0.1:4321"`, `tcp_whitelist = ["4321"]`} {
		if !strings.Contains(config, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, forbidden := range []string{"proxy_network", "enable_exit_node = true", "0.0.0.0:1234"} {
		if strings.Contains(config, forbidden) {
			t.Errorf("unexpected %s", forbidden)
		}
	}
}

func TestPeerConfigurationRejectsInjectionAndUnsupportedURLs(t *testing.T) {
	for _, value := range []string{"http://host:80", "udp://host:1\n[flags]", "tcp://user:password@host:2", "tcp://host", "file:///tmp/core"} {
		if _, err := parsePeers(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
	if peers, err := parsePeers("udp://relay.example:11010,tcp://127.0.0.1:11011"); err != nil || len(peers) != 2 {
		t.Fatalf("valid peers: %v %v", peers, err)
	}
}

type packet struct {
	kind string
	data []byte
}
type memorySignal struct{ in, out chan packet }

func (s memorySignal) Send(ctx context.Context, kind string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	select {
	case s.out <- packet{kind, data}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s memorySignal) Receive(ctx context.Context, kind string, value any) error {
	select {
	case packet := <-s.in:
		if packet.kind != kind {
			return errors.New("wrong message kind")
		}
		return json.Unmarshal(packet.data, value)
	case <-ctx.Done():
		return ctx.Err()
	}
}
func signalPair() (Signal, Signal) {
	a, b := make(chan packet, 4), make(chan packet, 4)
	return memorySignal{a, b}, memorySignal{b, a}
}

func TestUnavailableIsNegotiatedWithoutLaunchingCore(t *testing.T) {
	a, b := signalPair()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i, s := range []Signal{a, b} {
		wg.Add(1)
		go func(i int, s Signal) {
			defer wg.Done()
			role := []string{"customer", "merchant"}[i]
			_, _, err := open(ctx, role, s, bytes.Repeat([]byte{1}, 32), "session", options{core: filepath.Join(t.TempDir(), "absent"), peers: []string{"udp://relay.example:11010"}})
			if !errors.Is(err, ErrUnavailable) {
				t.Errorf("expected unavailable: %v", err)
			}
		}(i, s)
	}
	wg.Wait()
}

func TestOneUnavailableEndpointNotifiesItsAvailablePeer(t *testing.T) {
	a, b := signalPair()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	core, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for i, s := range []Signal{a, b} {
		go func(i int, s Signal) {
			path := core
			if i == 0 {
				path = filepath.Join(t.TempDir(), "absent")
			}
			_, _, err := open(ctx, []string{"customer", "merchant"}[i], s, bytes.Repeat([]byte{1}, 32), "session", options{core: path, peers: []string{"udp://relay.example:11010"}})
			results <- err
		}(i, s)
	}
	for range 2 {
		if err := <-results; !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected immediate unavailable at both ends: %v", err)
		}
	}
}

func TestCancelledSetupDoesNotCreateProcesses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a, _ := signalPair()
	_, _, err := open(ctx, "customer", a, bytes.Repeat([]byte{1}, 32), "session", options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled setup: %v", err)
	}
}

func TestDescriptorDoesNotAcceptArbitraryConfiguration(t *testing.T) {
	valid := descriptor{Network: strings.Repeat("a", 32), Key: strings.Repeat("b", 64), Port: 1234}
	if err := valid.validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []descriptor{{Network: valid.Network, Key: valid.Key, Port: 0}, {Network: "injected\n", Key: valid.Key, Port: 1234}, {Network: valid.Network, Key: "short", Port: 1234}} {
		if bad.validate() == nil {
			t.Fatal("accepted invalid descriptor")
		}
	}
}

func TestProbeHandshakeBindsSessionNetworkAndRole(t *testing.T) {
	secret := bytes.Repeat([]byte{1}, 32)
	base := handshakeToken(secret, "session", "network", "merchant")
	for _, bad := range [][]byte{handshakeToken(secret, "other", "network", "merchant"), handshakeToken(secret, "session", "other", "merchant"), handshakeToken(secret, "session", "network", "customer"), handshakeToken(bytes.Repeat([]byte{2}, 32), "session", "network", "merchant")} {
		if bytes.Equal(base, bad) {
			t.Fatal("probe handshake binding missing")
		}
	}
}

func TestRealNoTUNStreamAndCleanup(t *testing.T) {
	core := os.Getenv("PAIRSHELL_TEST_EASYTIER_CORE")
	if core == "" {
		t.Skip("set PAIRSHELL_TEST_EASYTIER_CORE for isolated real Core test")
	}
	runRealPair(t, options{core: core, local: true})
}

func TestRealForeignRelayStillWorksWithTransitRelayDisabled(t *testing.T) {
	core := os.Getenv("PAIRSHELL_TEST_EASYTIER_CORE")
	if core == "" {
		t.Skip("real Core opt-in")
	}
	port, err := reservePort()
	if err != nil {
		t.Fatal(err)
	}
	uri := fmt.Sprintf("tcp://127.0.0.1:%d", port)
	work := filepath.Join(t.TempDir(), "relay")
	if err := securefile.Mkdir(work); err != nil {
		t.Fatal(err)
	}
	d := descriptor{Network: strings.Repeat("c", 32), Key: strings.Repeat("d", 64), Port: 12345}
	config := renderConfig("customer", d, nil, 0, uri)
	config = strings.Replace(config, `ipv4 = "10.199.0.1"`, `ipv4 = "10.199.0.254"`, 1)
	config = strings.Replace(config, `relay_network_whitelist = ""`, `relay_network_whitelist = "*"`, 1)
	config = strings.Replace(config, "disable_relay_data = true", "disable_relay_data = false", 1)
	path := filepath.Join(work, "probe.toml")
	if err := securefile.Write(path, []byte(config)); err != nil {
		t.Fatal(err)
	}
	process, err := startCore(core, path, work)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	runRealPair(t, options{core: core, peers: []string{uri}, relayOnly: true})
}

func runRealPair(t *testing.T, opts options) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a, b := signalPair()
	type result struct {
		conn    net.Conn
		cleanup func()
		err     error
	}
	results := make(chan result, 2)
	for i, s := range []Signal{a, b} {
		go func(i int, s Signal) {
			conn, cleanup, err := open(ctx, []string{"customer", "merchant"}[i], s, bytes.Repeat([]byte{1}, 32), "test-session", opts)
			results <- result{conn, cleanup, err}
		}(i, s)
	}
	r1, r2 := <-results, <-results
	for _, r := range []result{r1, r2} {
		if r.cleanup != nil {
			defer r.cleanup()
		}
		if r.err != nil {
			t.Fatal(r.err)
		}
	}
	done := make(chan error, 1)
	go func() { _, err := io.Copy(r1.conn, r1.conn); done <- err }()
	payload := bytes.Repeat([]byte("No TUN"), 4096)
	if err := r2.conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(r2.conn, got); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("echo: %v", err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("echo remained after parent context cancellation")
	}
	r1.cleanup()
	r1.cleanup()
	r2.cleanup()
	r2.cleanup()
}
