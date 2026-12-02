package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedTerminalMerchantRejectsStaleAndMalformedRequests(t *testing.T) {
	m := &merchantWindow{}
	for _, test := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/merchant/terminal/terminal_list", "", 405},
		{"POST", "/merchant/terminal/control_consent", `{"attempt_id":1}`, 404},
		{"POST", "/merchant/terminal/terminal_list", `{}`, 400},
		{"POST", "/merchant/terminal/terminal_list", `{"attempt_id":1} {}`, 400},
		{"POST", "/merchant/terminal/terminal_list", `{"attempt_id":1}`, 409},
	} {
		r := httptest.NewRequest(test.method, "http://localhost"+test.path, strings.NewReader(test.body))
		w := httptest.NewRecorder()
		m.serve(w, r)
		if w.Code != test.status {
			t.Fatalf("%s %s: %d %s", test.method, test.path, w.Code, w.Body.String())
		}
	}
}

func TestManagedTerminalMerchantRequiresWindowAuthentication(t *testing.T) {
	d := &desktopServer{host: "localhost", secret: "window", merchant: &merchantWindow{}}
	for _, test := range []struct{ token, origin string }{{"", "http://localhost"}, {"window", "https://evil.example"}, {"window", ""}} {
		r := httptest.NewRequest("POST", "http://localhost/merchant/terminal/terminal_list", strings.NewReader(`{"attempt_id":1}`))
		r.Header.Set("X-PairShell", test.token)
		r.Header.Set("Origin", test.origin)
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("unauthenticated window request accepted: %d", w.Code)
		}
	}
}
