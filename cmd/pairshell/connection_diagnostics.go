package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"pairshell/internal/connectiondiag"
	"pairshell/internal/remote"
)

// Diagnostic mode is captured when a session begins. Updating the preference
// never changes an existing session or replays an operation.
type connectionDiagnosticSession struct {
	store *connectiondiag.Store
	id    string
}

func beginConnectionDiagnostics(ctx context.Context, store *connectiondiag.Store, role string) (context.Context, *connectionDiagnosticSession) {
	if store == nil {
		return ctx, nil
	}
	id, mode := store.BeginWithMode(role)
	session := &connectionDiagnosticSession{store: store, id: id}
	observed, err := remote.WithTransportDiagnostics(ctx, mode, func(event remote.ConnectionEvent) {
		store.Record(id, event)
	})
	if err != nil {
		store.Finish(id, "error", "无法应用连接测试方案")
		return ctx, session
	}
	return observed, session
}

func (s *connectionDiagnosticSession) connected() {
	if s != nil {
		s.store.Record(s.id, remote.ConnectionEvent{At: time.Now(), Stage: "ssh.connected", Message: "SSH 身份验证完成，会话已连接"})
	}
}

func (s *connectionDiagnosticSession) finish(state, failure string) {
	if s != nil {
		if state != "error" {
			failure = ""
		}
		s.store.Finish(s.id, state, failure)
	}
}

func (s *connectionDiagnosticSession) capture(ctx context.Context, merchant *remote.Merchant) {
	if s == nil {
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		s.store.Sample(s.id, merchant.RouteStatus())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (d *desktopServer) serveDiagnostics(w http.ResponseWriter, r *http.Request) {
	if d.diagnostics == nil {
		http.Error(w, "连接诊断未初始化", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.URL.Path == "/diagnostics" && r.Method == http.MethodGet {
		json.NewEncoder(w).Encode(d.diagnostics.Snapshot())
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Origin") != "http://"+d.host {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return
	}
	var input struct {
		Mode string `json:"mode"`
		ID   string `json:"id"`
		Note string `json:"note"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	decoder.DisallowUnknownFields()
	var extra any
	if decoder.Decode(&input) != nil || decoder.Decode(&extra) != io.EOF {
		http.Error(w, "诊断请求格式无效", http.StatusBadRequest)
		return
	}
	var err error
	switch r.URL.Path {
	case "/diagnostics/mode":
		err = d.diagnostics.SetMode(input.Mode)
	case "/diagnostics/note":
		err = d.diagnostics.Note(input.ID, input.Note)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	json.NewEncoder(w).Encode(d.diagnostics.Snapshot())
}
