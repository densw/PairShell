package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pairshell/internal/connectiondiag"
	"pairshell/internal/remote"
)

func TestConnectionDiagnosticsUsesWindowAuthentication(t *testing.T) {
	store, err := connectiondiag.New("")
	if err != nil {
		t.Fatal(err)
	}
	d := &desktopServer{host: "127.0.0.1:1234", secret: "window-secret", diagnostics: store}
	for _, tc := range []struct {
		method, path, body, token, origin string
		status                            int
	}{
		{"GET", "/diagnostics", "", "", "", 403},
		{"GET", "/diagnostics", "", "window-secret", "https://other.example", 403},
		{"GET", "/diagnostics", "", "window-secret", "", 200},
		{"POST", "/diagnostics/mode", `{"mode":"turn-tls"}`, "window-secret", "", 403},
		{"POST", "/diagnostics/mode", `{"mode":"turn-tls"}`, "window-secret", "http://127.0.0.1:1234", 200},
		{"POST", "/diagnostics/mode", `{"mode":"invented"}`, "window-secret", "http://127.0.0.1:1234", 400},
		{"POST", "/diagnostics/mode", `{"mode":"auto","token":"extra"}`, "window-secret", "http://127.0.0.1:1234", 400},
		{"POST", "/diagnostics/mode", `{"mode":"auto"}{}`, "window-secret", "http://127.0.0.1:1234", 400},
		{"GET", "/diagnostics/mode", "", "window-secret", "", 405},
	} {
		r := httptest.NewRequest(tc.method, "http://"+d.host+tc.path, strings.NewReader(tc.body))
		r.Header.Set("X-PairShell", tc.token)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s %s: status=%d, want=%d: %s", tc.method, tc.path, w.Code, tc.status, w.Body.String())
		}
	}
}

func TestDiagnosticModeChangesOnlyFutureSessions(t *testing.T) {
	store, _ := connectiondiag.New("")
	if err := store.SetMode("webrtc-direct"); err != nil {
		t.Fatal(err)
	}
	m := &merchantWindow{ctx: context.Background(), diagnostics: store}
	a := m.beginAttemptLocked()
	defer retireMerchantAttempt(a)
	if err := store.SetMode("turn-tcp"); err != nil {
		t.Fatal(err)
	}
	a.diagnostic.connected()
	if a.ctx.Err() != nil {
		t.Fatal("changing the next mode cancelled the current session")
	}
	a.diagnostic.finish("ended", "")
	b := m.beginAttemptLocked()
	defer retireMerchantAttempt(b)
	snapshot := store.Snapshot()
	if len(snapshot.Runs) != 2 || snapshot.Runs[0].Mode != "turn-tcp" || snapshot.Runs[1].Mode != "webrtc-direct" {
		t.Fatalf("per-attempt modes were changed: %+v", snapshot.Runs)
	}
	if snapshot.Runs[1].State != "ended" || len(snapshot.Runs[1].Events) == 0 {
		t.Fatal("completed connection evidence was lost")
	}
}

func TestConnectionDiagnosticNotesAreBoundToExistingRuns(t *testing.T) {
	store, _ := connectiondiag.New("")
	id := store.Begin("merchant")
	store.Record(id, remote.ConnectionEvent{At: time.Now(), Stage: "transport.fallback.start", Backend: "webrtc", Mode: "auto", Message: "tailcat 不可用，回退 WebRTC"})
	d := &desktopServer{host: "127.0.0.1:1234", secret: "owner", diagnostics: store}
	for _, item := range []struct {
		id     string
		status int
	}{{id, 200}, {"missing", 400}} {
		body, _ := json.Marshal(map[string]string{"id": item.id, "note": "跨运营商；中继 RTT 222 ms；下次测试 TURN TLS"})
		r := httptest.NewRequest("POST", "http://"+d.host+"/diagnostics/note", strings.NewReader(string(body)))
		r.Header.Set("X-PairShell", "owner")
		r.Header.Set("Origin", "http://"+d.host)
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		if w.Code != item.status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if got := store.Snapshot().Runs[0]; len(got.Issues) != 1 || len(got.Events) != 1 {
		t.Fatal("issue annotation changed connection evidence")
	}
}
