package localui

import (
	"net/http/httptest"
	"pairshell/internal/executor"
	"pairshell/internal/session"
	"strings"
	"testing"
	"time"
)

func TestTerminalBridgeRequiresAIAndRejectsHumanOverride(t *testing.T) {
	g := session.New("s", "p", time.Now().Add(time.Hour))
	g.Consent(session.Capabilities{Terminal: true}, false)
	m := executor.NewSystem(t.TempDir(), g.WithAuthorization, func(string, string, any) error { return nil })
	defer m.Close()
	b := Bridge{Token: "secret", Gate: g, Tasks: m}
	call := func(path, body string) int {
		r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		return w.Code
	}
	if code := call("/bridge/terminal_list", `{}`); code != 409 {
		t.Fatalf("AI consent bypass: %d", code)
	}
	if code := call("/bridge/terminal_list", `{"ai":false}`); code != 400 {
		t.Fatalf("actor override: %d", code)
	}
	if code := call("/human-terminal/terminal_list", `{}`); code != 404 {
		t.Fatalf("human namespace exposed: %d", code)
	}
	g.End()
}

func TestTerminalBridgeBoundsAndReadOnlyPause(t *testing.T) {
	g := session.New("s", "p", time.Now().Add(time.Hour))
	g.Consent(session.Capabilities{Terminal: true}, true)
	m := executor.NewSystem(t.TempDir(), g.WithAuthorization, func(string, string, any) error { return nil })
	defer m.Close()
	b := Bridge{Token: "secret", Gate: g, Tasks: m}
	for _, body := range []string{`{} {}`, `{"after":-1}`, `{"terminal_id":"x","data":"` + strings.Repeat("x", 16385) + `"}`} {
		r := httptest.NewRequest("POST", "http://localhost/bridge/terminal_write", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatalf("invalid body accepted: %d", w.Code)
		}
	}
	g.Pause()
	r := httptest.NewRequest("POST", "http://localhost/bridge/terminal_list", strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("paused read: %d %s", w.Code, w.Body.String())
	}
}

func TestHumanTerminalNamespaceCannotGrantConsentOrBypassTerminalCapability(t *testing.T) {
	g := session.New("s", "p", time.Now().Add(time.Hour))
	g.Consent(session.Capabilities{Terminal: true}, false)
	m := executor.NewSystem(t.TempDir(), g.WithAuthorization, func(string, string, any) error { return nil })
	defer m.Close()
	b := Bridge{Token: "secret", Gate: g, Tasks: m}
	call := func(path string) int {
		r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader(`{}`))
		r.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		b.ServeHumanTerminalHTTP(w, r)
		return w.Code
	}
	if code := call("/human-terminal/terminal_list"); code != 200 {
		t.Fatalf("human requires AI consent: %d", code)
	}
	if code := call("/human-terminal/consent"); code != 404 {
		t.Fatalf("consent exposed: %d", code)
	}
	g.End()
	if code := call("/human-terminal/terminal_list"); code != 409 {
		t.Fatalf("ended human allowed: %d", code)
	}
}
