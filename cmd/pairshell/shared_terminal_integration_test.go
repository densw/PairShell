package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"pairshell/internal/executor"
	"pairshell/internal/localui"
	"pairshell/internal/pairing"
	"pairshell/internal/remote"
	"pairshell/internal/server"
	"pairshell/internal/session"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Exercises real coordinator, authenticated SSH RPC, local reference adapter,
// machine-readable CLI and remote PTYs; neither command is a local shell call.
func TestSharedTerminalCLIOverAuthenticatedRemoteSession(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "webrtc")
	relay := httptest.NewTLSServer(server.New(server.Config{CreateToken: "create"}))
	defer relay.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	merchant, e := remote.Create(ctx, relay.URL, "create", relay.Client())
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	sub := filepath.Join(root, "child")
	if e = os.Mkdir(sub, 0700); e != nil {
		t.Fatal(e)
	}
	handler := &customerHandler{}
	var manager *executor.Manager
	var gate *session.Gate
	done := make(chan error, 1)
	go func() {
		done <- remote.ServeCustomer(ctx, merchant.Invite.URL(), relay.Client(), handler, func(tr pairing.Transcript, _ string) (*session.Gate, error) {
			gate = session.New(tr.SessionID, "peer", time.Now().Add(time.Hour))
			gate.Consent(session.Capabilities{Terminal: true}, true)
			manager = executor.NewSystem(root, gate.WithAuthorization, func(string, string, any) error { return nil })
			manager.SetStagedAuthorization(gate.StagedAuthorization)
			bridge := localui.Bridge{Token: "private", Gate: gate, Tasks: manager}
			handler.h = executor.SSHHandler{Manager: manager, Epoch: 1, RPCHandler: func(ch io.ReadWriteCloser) error {
				defer ch.Close()
				req, e := http.ReadRequest(bufio.NewReader(ch))
				if e != nil {
					return e
				}
				req.Header.Set("Authorization", "Bearer private")
				w := httptest.NewRecorder()
				if strings.HasPrefix(req.URL.Path, "/human-terminal/") {
					bridge.ServeHumanTerminalHTTP(w, req)
				} else {
					bridge.ServeHTTP(w, req)
				}
				return w.Result().Write(ch)
			}}
			return gate, nil
		})
	}()
	client, e := merchant.Connect(ctx, func(pairing.Transcript, string) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	defer func() {
		cancel()
		client.Close()
		if manager != nil {
			manager.Close()
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("customer did not stop")
		}
	}()
	ref := filepath.Join(t.TempDir(), "session.json")
	ready := make(chan string, 1)
	adapters := make(chan error, 1)
	go func() {
		adapters <- serveMerchantAdapters(ctx, client, merchant, []byte(merchant.Invite.MerchantKey), ref, func(s string) { ready <- s })
	}()
	select {
	case <-ready:
	case e := <-adapters:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cli := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		args = append(args[:1], append([]string{"--session", ref}, args[1:]...)...)
		if e := runTerminalCLI(ctx, args, &out); e != nil {
			t.Fatal(e)
		}
		return out.Bytes()
	}
	var first, second executor.TerminalSession
	if e = json.Unmarshal(cli("open", "--cwd", root), &first); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(cli("open", "--cwd", root), &second); e != nil {
		t.Fatal(e)
	}
	// Store shell state, cd into child, then use a second call to inspect it.
	set := "cd '" + sub + "'; PAIRSHELL_TAB=first\r"
	check := "printf 'STATE_%s_DIR_%s_END\\n' \"$PAIRSHELL_TAB\" \"$PWD\"\r"
	other := "printf 'OTHER_%s_END\\n' \"${PAIRSHELL_TAB:-empty}\"\r"
	if runtime.GOOS == "windows" {
		set = "Set-Location -LiteralPath '" + strings.ReplaceAll(sub, "'", "''") + "'; $env:PAIRSHELL_TAB='first'\r"
		check = "Write-Output ('STATE_'+$env:PAIRSHELL_TAB+'_DIR_'+(Get-Location).Path+'_END')\r"
		other = "Write-Output ('OTHER_'+[string]::IsNullOrEmpty($env:PAIRSHELL_TAB)+'_END')\r"
	}
	cli("write", "--terminal", first.TerminalID, "--data", set)
	cli("write", "--terminal", first.TerminalID, "--data", check)
	cli("write", "--terminal", second.TerminalID, "--data", other)
	readUntil := func(id, needle string) string {
		t.Helper()
		var all strings.Builder
		var cursor uint64
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var view executor.TerminalView
			if e := json.Unmarshal(cli("read", "--terminal", id, "--after", fmtUint(cursor)), &view); e != nil {
				t.Fatal(e)
			}
			for _, event := range view.Events {
				all.Write(event.Data)
			}
			cursor = view.Cursor
			if strings.Contains(all.String(), needle) {
				return all.String()
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("missing %q: %q", needle, all.String())
		return ""
	}
	firstOutput := readUntil(first.TerminalID, "STATE_first_DIR_")
	if !strings.Contains(firstOutput, sub) {
		t.Fatalf("cwd not preserved: %q", firstOutput)
	}
	expected := "OTHER_empty_END"
	if runtime.GOOS == "windows" {
		expected = "OTHER_True_END"
	}
	otherOutput := readUntil(second.TerminalID, expected)
	if strings.Contains(otherOutput, "STATE_first_DIR_") {
		t.Fatal("terminal outputs mixed")
	}
	// The same display feed is what the local read-only viewer consumes.
	view, e := manager.TerminalRead(first.TerminalID, 0)
	if e != nil || len(view.Events) == 0 {
		t.Fatalf("customer mirror: %+v %v", view, e)
	}
	// Launch the production MCP entry point in a real stdio subprocess, as Codex
	// does, and operate a third terminal through the official SDK.
	process := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSharedTerminalMCPHelper$")
	process.Env = append(os.Environ(), "PAIRSHELL_MCP_TEST_REFERENCE="+ref)
	process.Stderr = os.Stderr
	mcpClient, e := sdk.NewClient(&sdk.Implementation{Name: "terminal-integration", Version: "1"}, nil).Connect(ctx, &sdk.CommandTransport{Command: process}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer mcpClient.Close()
	tools, e := mcpClient.ListTools(ctx, nil)
	if e != nil || len(tools.Tools) != 14 {
		t.Fatalf("MCP tool catalog: %+v %v", tools, e)
	}
	toolCall := func(name string, args map[string]any) string {
		t.Helper()
		result, err := mcpClient.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError {
			t.Fatalf("MCP %s: %+v", name, result)
		}
		if len(result.Content) != 1 {
			t.Fatalf("MCP content: %+v", result)
		}
		return result.Content[0].(*sdk.TextContent).Text
	}
	var third executor.TerminalSession
	if e = json.Unmarshal([]byte(toolCall("terminal_open", map[string]any{"cwd": root})), &third); e != nil {
		t.Fatal(e)
	}
	mcpCommand := "printf '%s%s\\n' MCP_STDIO_ REMOTE"
	if runtime.GOOS == "windows" {
		mcpCommand = "Write-Output ('MCP_STDIO_'+'REMOTE')"
	}
	toolCall("terminal_write", map[string]any{"terminal_id": third.TerminalID, "data": mcpCommand})
	toolCall("terminal_send_key", map[string]any{"terminal_id": third.TerminalID, "key": "Enter"})
	readUntil(third.TerminalID, "MCP_STDIO_REMOTE")
	var mcpView executor.TerminalView
	if e = json.Unmarshal([]byte(toolCall("terminal_read", map[string]any{"terminal_id": third.TerminalID})), &mcpView); e != nil || len(mcpView.Events) == 0 {
		t.Fatalf("MCP display: %+v %v", mcpView, e)
	}
	toolCall("terminal_resize", map[string]any{"terminal_id": third.TerminalID, "cols": 100, "rows": 30})
	toolCall("terminal_list", map[string]any{})
	toolCall("terminal_close", map[string]any{"terminal_id": third.TerminalID})
	gate.Pause()
	var out bytes.Buffer
	if e := runTerminalCLI(ctx, []string{"write", "--session", ref, "--terminal", first.TerminalID, "--data", "echo forbidden\r"}, &out); e == nil || !strings.Contains(e.Error(), "SESSION_PAUSED") {
		t.Fatalf("pause failed: %v", e)
	}
	gate.Resume()
	cli("send-key", "--terminal", first.TerminalID, "--key", "Ctrl+C")
	cli("close", "--terminal", first.TerminalID)
	cli("close", "--terminal", second.TerminalID)
}

func fmtUint(n uint64) string { b, _ := json.Marshal(n); return string(b) }

func TestSharedTerminalMCPHelper(t *testing.T) {
	ref := os.Getenv("PAIRSHELL_MCP_TEST_REFERENCE")
	if ref == "" {
		return
	}
	os.Args = []string{"pairshell", "mcp", "--session", ref}
	if err := run(); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}
