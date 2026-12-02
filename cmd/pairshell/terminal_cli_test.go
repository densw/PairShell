package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTerminalCLIUsesProtectedBridgeAndLiteralData(t *testing.T) {
	var path string
	var args map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing auth")
		}
		json.NewDecoder(r.Body).Decode(&args)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	ref := filepath.Join(t.TempDir(), "session.json")
	raw, _ := json.Marshal(map[string]string{"url": srv.URL, "token": "secret"})
	os.WriteFile(ref, raw, 0600)
	var out bytes.Buffer
	err := runTerminalCLI(context.Background(), []string{"write", "--session", ref, "--terminal", "term-1", "--data", "echo hello\r"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/bridge/terminal_write" || args["data"] != "echo hello\r" || args["terminal_id"] != "term-1" {
		t.Fatalf("wrong request %s %#v", path, args)
	}
	if out.String() != "{\"ok\":true}\n" {
		t.Fatal(out.String())
	}
}

func TestTerminalCLIRejectsInvalidActionsAndInput(t *testing.T) {
	for _, args := range [][]string{{}, {"unknown"}, {"write", "--session", "x"}, {"open", "--session", "x", "--cols", "0"}, {"send-key", "--session", "x", "--terminal", "t", "--key", "F99"}, {"list", "--session", "x", "unexpected"}} {
		if err := runTerminalCLI(context.Background(), args, &bytes.Buffer{}); err == nil {
			t.Fatalf("accepted %#v", args)
		}
	}
}
