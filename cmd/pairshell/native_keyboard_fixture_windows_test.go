//go:build windows

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"pairshell/internal/executor"
	"pairshell/internal/history"
	"pairshell/internal/session"
	"pairshell/internal/sshbridge"
	"pairshell/internal/terminal"
)

// The opt-in test executable can replace the backend in an isolated native app
// copy. No fixture switch or bypass is compiled into the production backend.
func TestMain(m *testing.M) {
	root := os.Getenv("PAIRSHELL_NATIVE_KEYBOARD_FIXTURE")
	if root == "" {
		os.Exit(m.Run())
	}
	if err := runNativeKeyboardFixture(root); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runNativeKeyboardFixture(root string) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("fixture directory must be absolute")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("fixture requires an existing isolated directory")
	}
	for _, name := range []string{"completion_first.txt", "completion_second.txt", "single_target.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("native keyboard fixture\n"), 0600); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	record, err := os.OpenFile(filepath.Join(root, "terminal.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer record.Close()
	var recordMu sync.Mutex
	gate := session.NewWithIdleTimeout("native-keyboard-fixture", "local-fixture-peer", time.Now().Add(time.Hour), time.Hour)
	if err := gate.Consent(session.Capabilities{Terminal: true}, false); err != nil {
		return err
	}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = gate.RenewLease(time.Now().Add(30 * time.Second))
			}
		}
	}()
	manager := executor.NewSystem(root, gate.WithAuthorization, func(kind, task string, payload any) error {
		recordMu.Lock()
		defer recordMu.Unlock()
		return json.NewEncoder(record).Encode(map[string]any{"type": kind, "task": task, "payload": payload})
	})
	defer manager.Close()
	shell := terminal.DefaultShell() + ` -NoExit -Command "Import-Module PSReadLine; Set-PSReadLineOption -HistorySaveStyle SaveNothing"`
	handler := executor.SSHHandler{Manager: manager, Epoch: 1, ShellName: "powershell", Terminal: func(in io.Reader, out io.Writer, width, height uint32, resize <-chan sshbridge.Size) (int, error) {
		return manager.Terminal(1, shell, in, out, width, height, resize)
	}}
	_, hostPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	host, err := ssh.NewSignerFromKey(hostPrivate)
	if err != nil {
		return err
	}
	_, peerPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	peer, err := ssh.NewSignerFromKey(peerPrivate)
	if err != nil {
		return err
	}
	sshListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer sshListener.Close()
	go func() {
		connection, err := sshListener.Accept()
		if err == nil {
			_ = sshbridge.Serve(connection, host, peer.PublicKey(), handler)
		}
	}()
	connection, err := net.Dial("tcp", sshListener.Addr().String())
	if err != nil {
		return err
	}
	client, err := sshbridge.Client(connection, "native-keyboard-fixture", peer, host.PublicKey())
	if err != nil {
		connection.Close()
		return err
	}
	defer client.Close()
	store, err := history.New(filepath.Join(root, "history"))
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	secret := token()
	merchant := &merchantWindow{ctx: ctx, cancel: cancel, client: client, state: "已连接", phase: "active", attemptID: 1, system: "Windows native keyboard fixture"}
	merchant.active = &merchantAttempt{id: 1, ctx: ctx, cancel: cancel, client: client}
	desktop := &desktopServer{ctx: ctx, host: listener.Addr().String(), secret: secret, merchant: merchant, history: store}
	server := &http.Server{Handler: desktop, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go func() { _ = server.Serve(listener) }()
	metadata, err := json.Marshal(map[string]any{"host": desktop.host, "token": secret, "pid": os.Getpid()})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "session.json"), metadata, 0600); err != nil {
		return err
	}
	fmt.Printf("PAIRSHELL_WINDOW_URL=http://%s/#token=%s\n", desktop.host, secret)
	_, err = io.Copy(io.Discard, os.Stdin)
	return err
}
