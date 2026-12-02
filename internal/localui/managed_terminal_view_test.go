package localui

import (
	"encoding/json"
	"net/http/httptest"
	"pairshell/internal/session"
	"testing"
	"time"
)

func TestManagedTerminalViewerIsAuthenticatedAndReadOnly(t *testing.T) {
	s := New(session.New("tabs", "peer", time.Now().Add(time.Hour)), nil, nil)
	s.Host = "127.0.0.1:12345"
	for _, tc := range []struct {
		method, path string
		auth         bool
		want         int
	}{
		{"GET", "/api/terminals", false, 403},
		{"GET", "/api/terminals", true, 200},
		{"POST", "/api/terminals", true, 405},
		{"GET", "/api/terminal?terminal_id=missing", true, 404},
		{"POST", "/api/terminal?terminal_id=missing", true, 405},
		{"GET", "/api/terminal?terminal_id=missing&after=-1", true, 400},
	} {
		r := httptest.NewRequest(tc.method, "http://"+s.Host+tc.path, nil)
		if tc.auth {
			r.Header.Set("X-PairShell-Control", s.controlToken)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
		if tc.path == "/api/terminals" && w.Code == 200 {
			var got []any
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got == nil || len(got) != 0 {
				t.Errorf("expected empty list, got %s (%v)", w.Body, err)
			}
		}
	}
}
