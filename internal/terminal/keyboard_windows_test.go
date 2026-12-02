//go:build windows

package terminal

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests exercise the real Windows ConPTY and the default interactive
// PowerShell, rather than treating the command echo as proof of execution.
func TestWindowsPTYInteractiveKeys(t *testing.T) {
	dir := t.TempDir()
	p, err := Start(DefaultShell(), dir, os.Environ(), 120, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var mu sync.Mutex
	var out strings.Builder
	changed := make(chan struct{}, 1)
	go func() {
		b := make([]byte, 4096)
		seenQueries := 0
		for {
			n, err := p.Read(b)
			mu.Lock()
			out.Write(b[:n])
			all := out.String()
			mu.Unlock()
			queries := strings.Count(all, "\x1b[6n")
			for seenQueries < queries {
				p.Write([]byte("\x1b[1;1R"))
				seenQueries++
			}
			select {
			case changed <- struct{}{}:
			default:
			}
			if err != nil {
				return
			}
		}
	}()
	text := func() string { mu.Lock(); defer mu.Unlock(); return out.String() }
	write := func(s string) {
		t.Helper()
		if _, e := p.Write([]byte(s)); e != nil {
			t.Fatal(e)
		}
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	waitFile := func(name, want string) {
		t.Helper()
		deadline := time.NewTimer(12 * time.Second)
		defer deadline.Stop()
		poll := time.NewTicker(25 * time.Millisecond)
		defer poll.Stop()
		for {
			b, e := os.ReadFile(filepath.Join(dir, name))
			if e == nil && strings.TrimSpace(strings.TrimPrefix(string(b), "\xef\xbb\xbf")) == want {
				return
			}
			select {
			case <-deadline.C:
				t.Fatalf("%s was not written with %q; terminal=%q", name, want, text())
			case <-changed:
			case <-poll.C:
			}
		}
	}
	write("Set-PSReadLineOption -HistorySaveStyle SaveNothing; [IO.File]::WriteAllText(" + quote(filepath.Join(dir, "ready")) + ",'ready')\r")
	waitFile("ready", "ready")
	if err = os.WriteFile(filepath.Join(dir, "pairshell_completion_target.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	write("(Get-Item .\\pairshell_completion_tar\t).Name | Set-Content -Encoding UTF8 " + quote(filepath.Join(dir, "completed")) + "\r")
	waitFile("completed", "pairshell_completion_target.txt")
	t.Log("Tab completed a fixture path in the real PowerShell")
	if err = os.Remove(filepath.Join(dir, "completed")); err != nil {
		t.Fatal(err)
	}
	write("\x1b[A\r")
	waitFile("completed", "pairshell_completion_target.txt")
	t.Log("Up recalled and executed the previous command")
	for _, name := range []string{"pairshell_cycle_first.txt", "pairshell_cycle_second.txt"} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("(Get-Item .\\pairshell_cycle_\t\t).Name | Set-Content -Encoding UTF8 " + quote(filepath.Join(dir, "cycled")) + "\r")
	waitFile("cycled", "pairshell_cycle_second.txt")
	write("(Get-Item .\\pairshell_cycle_\t\t\x1b[Z).Name | Set-Content -Encoding UTF8 " + quote(filepath.Join(dir, "reversed")) + "\r")
	waitFile("reversed", "pairshell_cycle_first.txt")
	t.Log("Repeated Tab cycles matching paths and Shift+Tab reverses completion")
	write("Start-Sleep -Seconds 60\r")
	// Wait until the command has reached the shell before sending the interrupt.
	deadline := time.NewTimer(5 * time.Second)
	ansi := regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07]*(?:\x07|\x1b\\)`)
	for !strings.Contains(ansi.ReplaceAllString(text(), ""), "Start-Sleep -Seconds 60\r\n") {
		select {
		case <-deadline.C:
			t.Fatalf("sleep command did not reach PTY: %q", text())
		case <-changed:
		}
	}
	deadline.Stop()
	beforeInterrupt := len(text())
	write("\x03")
	interruptDeadline := time.NewTimer(5 * time.Second)
	for !strings.Contains(ansi.ReplaceAllString(text()[beforeInterrupt:], ""), "PS "+dir+">") {
		select {
		case <-interruptDeadline.C:
			t.Fatalf("Ctrl+C did not restore prompt: %q", text())
		case <-changed:
		}
	}
	interruptDeadline.Stop()
	write("[IO.File]::WriteAllText(" + quote(filepath.Join(dir, "interrupted")) + ",'interrupted')\r")
	waitFile("interrupted", "interrupted")
	t.Log("Ctrl+C interrupted the long-running command and accepted new input")
}
