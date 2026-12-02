package easytier

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundledDefaultsNeedNoUserConfiguration(t *testing.T) {
	t.Setenv("PAIRSHELL_EASYTIER_CORE", "")
	t.Setenv("PAIRSHELL_EASYTIER_PEERS", "")
	opts, err := configuredOptions()
	if err != nil || len(opts.peers) != 2 || opts.peers[0] != "tcp://167.104.165.174:11010" || opts.peers[1] != "udp://167.104.165.174:11010" {
		t.Fatalf("missing automatic discovery/relay defaults: %v %v", opts.peers, err)
	}
	executable, err := os.Executable()
	if err != nil || filepath.Dir(opts.core) != filepath.Dir(executable) || !strings.HasPrefix(filepath.Base(opts.core), "easytier-core") {
		t.Fatalf("bundled Core is not resolved beside backend: %q %v", opts.core, err)
	}
}

func TestOperatorOverrideDoesNotSilentlyFallback(t *testing.T) {
	t.Setenv("PAIRSHELL_EASYTIER_PEERS", "tcp://127.0.0.1:23456")
	opts, err := configuredOptions()
	if err != nil || len(opts.peers) != 1 || opts.peers[0] != "tcp://127.0.0.1:23456" {
		t.Fatalf("operator override ignored: %v %v", opts.peers, err)
	}
	t.Setenv("PAIRSHELL_EASYTIER_PEERS", "invalid://node:11010")
	if _, err := configuredOptions(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("invalid explicit override silently fell back: %v", err)
	}
}

func TestRealBundledDiscoveryAndRelay(t *testing.T) {
	core := os.Getenv("PAIRSHELL_TEST_EASYTIER_CORE")
	if core == "" || os.Getenv("PAIRSHELL_TEST_OFFICIAL_EASYTIER") != "1" {
		t.Skip("opt in to the operator-owned public relay acceptance")
	}
	t.Setenv("PAIRSHELL_EASYTIER_PEERS", "")
	opts, err := configuredOptions()
	if err != nil {
		t.Fatal(err)
	}
	opts.core = core
	opts.relayOnly = true
	runRealPair(t, opts)
}

func TestRealOfficialUDPRelay(t *testing.T) {
	core := os.Getenv("PAIRSHELL_TEST_EASYTIER_CORE")
	if core == "" || os.Getenv("PAIRSHELL_TEST_OFFICIAL_EASYTIER") != "1" {
		t.Skip("opt in to the operator-owned UDP relay acceptance")
	}
	runRealPair(t, options{core: core, peers: []string{"udp://167.104.165.174:11010"}, relayOnly: true})
}
