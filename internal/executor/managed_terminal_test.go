package executor

import (
	"context"
	"errors"
	"io"
	"os"
	"pairshell/internal/session"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func managedManager(t *testing.T, ai bool) (*Manager, *session.Gate) {
	t.Helper()
	g := session.New("managed", "peer", time.Now().Add(time.Hour))
	if err := g.Consent(session.Capabilities{Terminal: true}, ai); err != nil {
		t.Fatal(err)
	}
	m := NewSystem(t.TempDir(), g.WithAuthorization, func(string, string, any) error { return nil })
	m.SetStagedAuthorization(g.StagedAuthorization)
	t.Cleanup(func() {
		m.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := m.Wait(ctx); err != nil {
			t.Error(err)
		}
	})
	return m, g
}

func managedOutput(t *testing.T, m *Manager, id, marker string) string {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for {
		view, err := m.TerminalRead(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		for _, event := range view.Events {
			out.Write(event.Data)
		}
		if strings.Contains(out.String(), marker) {
			return out.String()
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing %q in %q", marker, out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestManagedTerminalsKeepIndependentPersistentShells(t *testing.T) {
	m, _ := managedManager(t, true)
	firstDir, secondDir := filepath.Join(m.WorkingDirectory(), "first"), filepath.Join(m.WorkingDirectory(), "second")
	for _, dir := range []string{firstDir, secondDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	a, err := m.TerminalOpen(1, true, "", m.WorkingDirectory(), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.TerminalOpen(1, true, "", secondDir, 90, 30)
	if err != nil {
		t.Fatal(err)
	}
	if a.TerminalID == b.TerminalID || len(m.TerminalList()) != 2 {
		t.Fatal("sessions were not distinct")
	}
	command := "cd first\n"
	if runtime.GOOS == "windows" {
		command = "Set-Location first\r"
	}
	if err = m.TerminalWrite(1, true, a.TerminalID, command); err != nil {
		t.Fatal(err)
	}
	command = "printf 'CWD_%s\\n' \"$PWD\"\n"
	if runtime.GOOS == "windows" {
		command = "Write-Output ('CWD_' + (Get-Location).Path)\r"
	}
	if err = m.TerminalWrite(1, true, a.TerminalID, command); err != nil {
		t.Fatal(err)
	}
	managedOutput(t, m, a.TerminalID, "CWD_"+firstDir)
	if err = m.TerminalWrite(1, true, b.TerminalID, command); err != nil {
		t.Fatal(err)
	}
	managedOutput(t, m, b.TerminalID, "CWD_"+secondDir)
	if err = m.TerminalResize(1, true, a.TerminalID, 100, 40); err != nil {
		t.Fatal(err)
	}
	v, _ := m.TerminalRead(a.TerminalID, 0)
	if v.Width != 100 || v.Height != 40 {
		t.Fatal("resize missing")
	}
	if err = m.TerminalClose(1, true, a.TerminalID); err != nil {
		t.Fatal(err)
	}
	if err = m.TerminalWrite(1, true, a.TerminalID, "ignored"); err == nil {
		t.Fatal("closed input accepted")
	}
	if err = m.TerminalWrite(1, true, b.TerminalID, "echo STILL_ALIVE\r\n"); err != nil {
		t.Fatal(err)
	}
	managedOutput(t, m, b.TerminalID, "STILL_ALIVE")
}

func TestManagedTerminalAuthorizationAndValidation(t *testing.T) {
	m, g := managedManager(t, false)
	if _, err := m.TerminalOpen(1, true, "", "", 80, 24); err == nil {
		t.Fatal("AI without consent")
	}
	for _, size := range [][2]uint32{{0, 24}, {1001, 24}, {80, 0}, {80, 1001}} {
		if _, err := m.TerminalOpen(1, false, "", "", size[0], size[1]); err == nil {
			t.Fatal("bad dimensions accepted")
		}
	}
	a, err := m.TerminalOpen(1, false, "", "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.TerminalWrite(1, true, a.TerminalID, "bad"); err == nil {
		t.Fatal("AI write without consent")
	}
	if err = m.TerminalWrite(1, false, a.TerminalID, strings.Repeat("x", 16385)); err == nil {
		t.Fatal("oversized input")
	}
	if err = m.TerminalWrite(1, false, "unknown", "x"); err == nil {
		t.Fatal("unknown terminal accepted")
	}
	if _, err = m.TerminalRead("unknown", 0); err == nil {
		t.Fatal("unknown terminal read")
	}
	if err = g.Pause(); err != nil {
		t.Fatal(err)
	}
	if err = m.TerminalWrite(1, false, a.TerminalID, "echo forbidden\r"); err == nil {
		t.Fatal("paused input")
	}
	if err = m.TerminalResize(1, false, a.TerminalID, 90, 30); err == nil {
		t.Fatal("paused resize")
	}
	if err = g.Resume(); err != nil {
		t.Fatal(err)
	}
	if err = m.TerminalWrite(1, false, a.TerminalID, "echo RESUMED\r\n"); err != nil {
		t.Fatal(err)
	}
	managedOutput(t, m, a.TerminalID, "RESUMED")
	m.Close()
	if _, err = m.TerminalOpen(1, false, "", "", 80, 24); err == nil {
		t.Fatal("open after shutdown")
	}
}

func TestManagedTerminalsBoundLifetimeAndAuditFailure(t *testing.T) {
	m, _ := managedManager(t, true)
	for i := 0; i < 8; i++ {
		if _, err := m.TerminalOpen(1, true, "", "", 80, 24); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.TerminalOpen(1, true, "", "", 80, 24); err == nil {
		t.Fatal("unbounded terminal count")
	}
	m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := m.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	for _, item := range m.TerminalList() {
		if item.State == "RUNNING" || item.State == "OPENING" {
			t.Fatal("terminal survived end")
		}
	}
	var fail atomic.Bool
	x := NewSystem(t.TempDir(), func(_ uint64, _ string, _ bool, f func() error) error { return f() }, func(string, string, any) error {
		if fail.Load() {
			return errors.New("disk full")
		}
		return nil
	})
	defer x.Close()
	a, err := x.TerminalOpen(1, true, "", "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	if err = x.TerminalWrite(1, true, a.TerminalID, "echo NEVER\r\n"); err == nil {
		t.Fatal("audit failed input accepted")
	}
	if _, err = x.TerminalOpen(1, true, "", "", 80, 24); err == nil {
		t.Fatal("audit failure did not revoke manager")
	}
}

func TestManagedTerminalPauseDiscardsStagedInputButKeepsOutput(t *testing.T) {
	m, g := managedManager(t, true)
	staged, release := make(chan struct{}), make(chan struct{})
	var blockInput atomic.Bool
	m.record = func(kind, _ string, _ any) error {
		if kind == "terminal.input.intent" && blockInput.Load() {
			close(staged)
			<-release
		}
		return nil
	}
	a, err := m.TerminalOpen(1, true, "", "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	command := "printf '%s%s\\n' BEFORE_ PAUSE; sleep 0.4; printf '%s%s\\n' DURING_ PAUSE\n"
	if runtime.GOOS == "windows" {
		command = "Write-Output ('BEFORE_'+'PAUSE'); Start-Sleep -Milliseconds 400; Write-Output ('DURING_'+'PAUSE')\r"
	}
	if err = m.TerminalWrite(1, true, a.TerminalID, command); err != nil {
		t.Fatal(err)
	}
	managedOutput(t, m, a.TerminalID, "BEFORE_PAUSE")
	if err = g.Pause(); err != nil {
		t.Fatal(err)
	}
	managedOutput(t, m, a.TerminalID, "DURING_PAUSE")
	if err = g.Resume(); err != nil {
		t.Fatal(err)
	}
	blockInput.Store(true)
	done := make(chan error, 1)
	go func() { done <- m.TerminalWrite(1, true, a.TerminalID, "echo SHOULD_NOT_EXECUTE\r\n") }()
	<-staged
	if err = g.Pause(); err != nil {
		t.Fatal(err)
	}
	if err = g.Resume(); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; err == nil {
		t.Fatal("staged input survived pause/resume")
	}
}

func TestManagedTerminalRetainsBoundedClosedHistoryAndValidatesCwd(t *testing.T) {
	m, _ := managedManager(t, true)
	for i := 0; i < maxRetainedTerminals+4; i++ {
		if _, err := m.TerminalOpen(1, true, "pairshell-no-such-shell-executable", "", 80, 24); err == nil {
			t.Fatal("invalid shell started")
		}
	}
	if len(m.TerminalList()) != maxRetainedTerminals {
		t.Fatal("unbounded retained sessions")
	}
	if _, err := m.TerminalOpen(1, true, "", filepath.Join(m.WorkingDirectory(), "missing"), 80, 24); err == nil {
		t.Fatal("missing directory accepted")
	}
	file := filepath.Join(m.WorkingDirectory(), "file")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.TerminalOpen(1, true, "", file, 80, 24); err == nil {
		t.Fatal("file cwd accepted")
	}
	outside := t.TempDir()
	a, err := m.TerminalOpen(1, true, "", outside, 80, 24)
	if err != nil {
		t.Fatalf("system directory incorrectly sandboxed: %v", err)
	}
	if a.Cwd != outside {
		t.Fatal("outside initial cwd lost")
	}
}

func TestManagedTerminalCleanExitAndRequestedCloseAreClosed(t *testing.T) {
	m, _ := managedManager(t, true)
	a, err := m.TerminalOpen(1, true, "", "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	command := "printf '%s%s\\n' FINAL_ BYTES; exit 0\n"
	if runtime.GOOS == "windows" {
		command = "Write-Output ('FINAL_'+'BYTES'); exit 0\r"
	}
	if err = m.TerminalWrite(1, true, a.TerminalID, command); err != nil {
		t.Fatal(err)
	}
	waitState := func(id string) TerminalSession {
		deadline := time.Now().Add(10 * time.Second)
		for {
			for _, item := range m.TerminalList() {
				if item.TerminalID == id && (item.State == "CLOSED" || item.State == "FAILED") {
					return item
				}
			}
			if time.Now().After(deadline) {
				view, _ := m.TerminalRead(id, 0)
				t.Fatalf("terminal did not exit: %+v, view=%+v", m.TerminalList(), view)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	ended := waitState(a.TerminalID)
	if ended.State != "CLOSED" || ended.ExitCode == nil || *ended.ExitCode != 0 {
		t.Fatalf("clean exit: %+v", ended)
	}
	managedOutput(t, m, a.TerminalID, "FINAL_BYTES")
	b, err := m.TerminalOpen(1, true, "", "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.TerminalClose(1, true, b.TerminalID); err != nil {
		t.Fatal(err)
	}
	if ended = waitState(b.TerminalID); ended.State != "CLOSED" {
		t.Fatalf("requested close: %+v", ended)
	}
}

func TestManagedTerminalEndClassifiesExpectedReadErrorsButNotAuditFailure(t *testing.T) {
	for _, readErr := range []error{nil, io.EOF, io.ErrClosedPipe, os.ErrClosed, syscall.EIO} {
		if state := managedTerminalEndState(readErr, nil, 0, false); state != "CLOSED" {
			t.Fatalf("expected PTY shutdown %v: %s", readErr, state)
		}
	}
	if state := managedTerminalEndState(io.ErrClosedPipe, errors.New("killed"), -1, true); state != "CLOSED" {
		t.Fatal("intentional close failed")
	}
	if state := managedTerminalEndState(managedAuditError{io.ErrClosedPipe}, nil, 0, true); state != "FAILED" {
		t.Fatal("audit failure hidden by intentional close")
	}
	if state := managedTerminalEndState(errors.New("unexpected I/O"), nil, 0, false); state != "FAILED" {
		t.Fatal("unexpected read failure hidden")
	}
}
