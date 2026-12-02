package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// The desktop server already enforces window-token and same-origin checks.
// Bind every request to the active attempt so stale tabs cannot reach a new peer.
func (m *merchantWindow) serveManagedTerminal(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method", 405)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/merchant/terminal/")
	switch name {
	case "terminal_open", "terminal_list", "terminal_read", "terminal_write", "terminal_send_key", "terminal_resize", "terminal_close":
	default:
		http.NotFound(w, r)
		return
	}
	var args map[string]json.RawMessage
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	var tail any
	if d.Decode(&args) != nil || args == nil || d.Decode(&tail) != io.EOF {
		http.Error(w, "invalid request", 400)
		return
	}
	var attemptID uint64
	if json.Unmarshal(args["attempt_id"], &attemptID) != nil {
		http.Error(w, "attempt_id required", 400)
		return
	}
	delete(args, "attempt_id")
	m.mu.Lock()
	client := m.client
	attempt := m.active
	valid := client != nil && attempt != nil && m.state == "已连接" && attemptID == m.attemptID && attempt.id == attemptID
	m.mu.Unlock()
	if !valid {
		http.Error(w, "connection attempt no longer active", 409)
		return
	}
	body, e := json.Marshal(args)
	if e != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	req, e := http.NewRequest("POST", "http://customer/human-terminal/"+name, bytes.NewReader(body))
	if e != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	status, response, e := merchantRPC(client, req, 2<<20, 20*time.Second)
	if e != nil {
		http.Error(w, "NO_ROUTE", 503)
		return
	}
	m.mu.Lock()
	current := m.client == client && m.active == attempt && m.attemptID == attemptID
	m.mu.Unlock()
	if !current {
		http.Error(w, "connection attempt no longer active", 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(response)
}
