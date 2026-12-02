//go:build windows

package easytier

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The child runs the test executable as a Core-shaped process, before testing
// parses Core's arguments. It binds only an ephemeral loopback TCP listener.
func init() {
	mode := os.Getenv("PAIRSHELL_EASYTIER_STARTUP_FIXTURE")
	if mode == "" {
		return
	}
	if err := os.WriteFile(os.Getenv("PAIRSHELL_EASYTIER_STARTUP_PID"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		os.Exit(38)
	}
	switch mode {
	case "exit":
		time.Sleep(100 * time.Millisecond)
		os.Exit(37)
	case "ready":
		var address string
		for i, arg := range os.Args[:len(os.Args)-1] {
			if arg == "-r" {
				address = os.Args[i+1]
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		listener, err := net.Listen("tcp4", address)
		if err != nil {
			os.Exit(39)
		}
		for {
			conn, err := listener.Accept()
			if err != nil {
				os.Exit(40)
			}
			conn.Close()
		}
	case "hang":
		for {
			time.Sleep(time.Second)
		}
	default:
		os.Exit(41)
	}
}

func coreStartupFixture(t *testing.T, mode string) (string, string) {
	t.Helper()
	work := t.TempDir()
	marker := filepath.Join(work, "child.pid")
	t.Setenv("PAIRSHELL_EASYTIER_STARTUP_FIXTURE", mode)
	t.Setenv("PAIRSHELL_EASYTIER_STARTUP_PID", marker)
	return work, marker
}

func assertStartupChildStopped(t *testing.T, marker string) {
	t.Helper()
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal("startup fixture did not publish its PID:", err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return // The exited child has already been reaped.
	}
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	if result, err := windows.WaitForSingleObject(handle, 1000); err != nil || result != windows.WAIT_OBJECT_0 {
		t.Fatalf("startup failure left the child alive: result=%d error=%v", result, err)
	}
}

func TestCoreStartupRejectsDelayedProcessExit(t *testing.T) {
	work, marker := coreStartupFixture(t, "exit")
	p, err := startCore(os.Args[0], "private-config-must-not-be-logged.toml", work)
	if p != nil {
		defer p.Close()
	}
	if err == nil {
		t.Fatal("a spawned process is not ready: delayed startup exit must be rejected")
	}
	var exited interface{ CoreStartupExitCode() uint32 }
	if !errors.As(err, &exited) || exited.CoreStartupExitCode() != 37 {
		t.Fatalf("startup error must retain the exit code: %v", err)
	}
	if !strings.Contains(err.Error(), "0x00000025") || strings.Contains(err.Error(), "private-config") || strings.Contains(err.Error(), work) {
		t.Fatalf("startup error must contain only safe status evidence: %v", err)
	}
	assertStartupChildStopped(t, marker)
}

func TestCoreStartupWaitsForActualRPCListener(t *testing.T) {
	work, marker := coreStartupFixture(t, "ready")
	p, err := startCore(os.Args[0], "fixture.toml", work)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	native := p.(*coreProcess)
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(native.rpc)), 100*time.Millisecond)
	if err != nil {
		t.Fatal("startCore returned before the RPC listener was ready:", err)
	}
	conn.Close()
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	assertStartupChildStopped(t, marker)
}

func TestCoreStartupTimeoutReclaimsUnreadyProcess(t *testing.T) {
	work, marker := coreStartupFixture(t, "hang")
	started := time.Now()
	p, err := startCore(os.Args[0], "fixture.toml", work)
	if p != nil {
		defer p.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "startup readiness timed out") {
		t.Fatalf("a process with no RPC listener must fail within the startup budget: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 4*time.Second || elapsed > 8*time.Second {
		t.Fatalf("unexpected startup timeout duration: %v", elapsed)
	}
	assertStartupChildStopped(t, marker)
}
