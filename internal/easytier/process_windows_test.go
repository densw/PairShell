//go:build windows

package easytier

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"pairshell/internal/securefile"
)

func TestRealManagementRPCRejectsLoopbackConfigRead(t *testing.T) {
	core := os.Getenv("PAIRSHELL_TEST_EASYTIER_CORE")
	if core == "" {
		t.Skip("real Core fixture opt-in")
	}
	cli := filepath.Join(filepath.Dir(core), "easytier-cli.exe")
	if _, err := os.Stat(cli); err != nil {
		t.Skip("matching CLI required for RPC-denial check")
	}
	work := filepath.Join(t.TempDir(), "private")
	if err := securefile.Mkdir(work); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(work, "probe.toml")
	d := descriptor{Network: strings.Repeat("a", 32), Key: strings.Repeat("b", 64), Port: 12345}
	if err := securefile.Write(config, []byte(renderConfig("customer", d, nil, 0, "tcp://127.0.0.1:0"))); err != nil {
		t.Fatal(err)
	}
	p, err := startCore(core, config, work)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	native := p.(*coreProcess)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(native.rpc))
	deadline := time.Now().Add(5 * time.Second)
	listening := false
	for time.Now().Before(deadline) {
		if conn, err := net.DialTimeout("tcp4", addr, 100*time.Millisecond); err == nil {
			conn.Close()
			listening = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !listening {
		t.Fatal("Core did not bind RPC fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, cli, "-p", addr, "node", "config")
	command.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	output, err := command.CombinedOutput()
	if err == nil || bytes.Contains(output, []byte(d.Key)) {
		t.Fatal("management RPC exposed private config")
	}
}

func TestJobOwnerHelper(t *testing.T) {
	if os.Getenv("PAIRSHELL_EASYTIER_JOB_HELPER") != "1" {
		t.Skip("subprocess fixture")
	}
	p, err := startCore(os.Getenv("PAIRSHELL_TEST_EASYTIER_CORE"), os.Getenv("PAIRSHELL_EASYTIER_TEST_CONFIG"), os.Getenv("PAIRSHELL_EASYTIER_TEST_WORK"))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	native := p.(*coreProcess)
	pid, err := windows.GetProcessId(native.process)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(os.Getenv("PAIRSHELL_EASYTIER_TEST_MARKER"), []byte(strconv.Itoa(int(pid))), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Second)
}

func TestJobOwnerDeathReclaimsRealCore(t *testing.T) {
	core := os.Getenv("PAIRSHELL_TEST_EASYTIER_CORE")
	if core == "" {
		t.Skip("real Core fixture opt-in")
	}
	work := filepath.Join(t.TempDir(), "private")
	if err := securefile.Mkdir(work); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(work, "probe.toml")
	d := descriptor{Network: strings.Repeat("a", 32), Key: strings.Repeat("b", 64), Port: 12345}
	if err := securefile.Write(config, []byte(renderConfig("customer", d, nil, 0, "tcp://127.0.0.1:0"))); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(work, "pid")
	owner := exec.Command(os.Args[0], "-test.run=^TestJobOwnerHelper$", "-test.timeout=35s")
	owner.Env = append(os.Environ(), "PAIRSHELL_EASYTIER_JOB_HELPER=1", "PAIRSHELL_EASYTIER_TEST_WORK="+work, "PAIRSHELL_EASYTIER_TEST_CONFIG="+config, "PAIRSHELL_EASYTIER_TEST_MARKER="+marker)
	owner.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { owner.Process.Kill(); owner.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	var pid int
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(marker); err == nil {
			pid, _ = strconv.Atoi(string(b))
			if pid > 0 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid < 1 {
		t.Fatal("owner fixture did not publish child PID")
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if result, err := windows.WaitForSingleObject(handle, 5000); err != nil || result != windows.WAIT_OBJECT_0 {
		t.Fatalf("Core remained after owner death: %d %v", result, err)
	}
	// Job cleanup is intentionally not described as configuration cleanup.
	if _, err := os.Stat(config); err != nil {
		t.Fatal("fixture should retain config until outer supervisor cleanup")
	}
}
