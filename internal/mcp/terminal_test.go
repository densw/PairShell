package mcp

import (
	"context"
	"encoding/json"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestTerminalSDKToolsValidateAndForward(t *testing.T) {
	var calls atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/bridge/terminal_write" || r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("wrong route %s", r.URL.Path)
		}
		var a TerminalWrite
		if e := json.NewDecoder(r.Body).Decode(&a); e != nil || a.TerminalID != "term-1" || a.Data != "whoami\r" {
			t.Errorf("wrong args %+v %v", a, e)
		}
		w.Write([]byte(`{"written":true}`))
	}))
	defer h.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	addTerminalTools(s, &bridge{Reference{h.URL, "token"}, h.Client()})
	ct, st := sdk.NewInMemoryTransports()
	ss, e := s.Connect(ctx, st, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer ss.Close()
	cs, e := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cs.Close()
	list, e := cs.ListTools(ctx, nil)
	if e != nil || len(list.Tools) != 7 {
		t.Fatalf("tools: %+v %v", list, e)
	}
	for _, a := range []map[string]any{{"cols": 1}, {"cols": 1001}, {"rows": 1001}} {
		r, e := cs.CallTool(ctx, &sdk.CallToolParams{Name: "terminal_open", Arguments: a})
		if e == nil && !r.IsError {
			t.Fatalf("bad dimensions accepted %+v", a)
		}
	}
	for _, a := range []map[string]any{{"terminal_id": "t", "data": "hello", "ai": false}, {"terminal_id": "t", "data": ""}, {"terminal_id": "", "data": "x"}} {
		r, e := cs.CallTool(ctx, &sdk.CallToolParams{Name: "terminal_write", Arguments: a})
		if e == nil && !r.IsError {
			t.Fatalf("invalid input accepted %+v", a)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid calls reached bridge: %d", calls.Load())
	}
	r, e := cs.CallTool(ctx, &sdk.CallToolParams{Name: "terminal_write", Arguments: map[string]any{"terminal_id": "term-1", "data": "whoami\r"}})
	if e != nil || r.IsError || calls.Load() != 1 {
		t.Fatalf("forward: %+v %v calls=%d", r, e, calls.Load())
	}
}
