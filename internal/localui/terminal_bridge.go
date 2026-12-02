package localui

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"pairshell/internal/mcp"
	"strings"
	"unicode/utf8"
)

type terminalArguments struct {
	Epoch      uint64 `json:"authorization_epoch"`
	TerminalID string `json:"terminal_id"`
	Shell      string `json:"shell"`
	Cwd        string `json:"cwd"`
	Cols       uint32 `json:"cols"`
	Rows       uint32 `json:"rows"`
	After      uint64 `json:"after"`
	Data       string `json:"data"`
	Key        string `json:"key"`
}

// ServeHumanTerminalHTTP is used only by the authenticated peer's human UI
// namespace. The Agent adapter admits /bridge/ only and cannot select this path.
func (b Bridge) ServeHumanTerminalHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/human-terminal/terminal_") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if b.Token == "" || r.Method != "POST" || r.Header.Get("Origin") != "" || !equal(r.Header.Get("Authorization"), "Bearer "+b.Token) {
		http.Error(w, "forbidden", 403)
		return
	}
	b.serveTerminal(w, r, strings.TrimPrefix(r.URL.Path, "/human-terminal/"), false)
}

func (b Bridge) serveTerminal(w http.ResponseWriter, r *http.Request, name string, ai bool) {
	var a terminalArguments
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	var tail any
	if d.Decode(&a) != nil || d.Decode(&tail) != io.EOF || len(a.TerminalID) > 128 || len(a.Data) > 16384 || !utf8.ValidString(a.Data) {
		http.Error(w, "invalid terminal request", 400)
		return
	}
	s := b.Gate.Snapshot()
	if a.Epoch == 0 {
		a.Epoch = s.AuthorizationEpoch
	}
	var out any
	var err error
	// Viewing already-authorized output remains possible while input is paused.
	if name == "terminal_list" || name == "terminal_read" {
		if a.Epoch != s.AuthorizationEpoch || s.State == "ENDED" {
			err = errors.New("SESSION_REVOKED")
		} else if (s.State != "ACTIVE" && s.State != "PAUSED") || !s.Capabilities.Terminal || (ai && !s.AI) {
			err = errors.New("CONSENT_REQUIRED")
		}
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	switch name {
	case "terminal_open":
		if a.Cols == 0 {
			a.Cols = 80
		}
		if a.Rows == 0 {
			a.Rows = 24
		}
		out, err = b.Tasks.TerminalOpen(a.Epoch, ai, a.Shell, a.Cwd, a.Cols, a.Rows)
	case "terminal_list":
		out = b.Tasks.TerminalList()
	case "terminal_read":
		out, err = b.Tasks.TerminalRead(a.TerminalID, a.After)
	case "terminal_write":
		err = b.Tasks.TerminalWrite(a.Epoch, ai, a.TerminalID, a.Data)
		out = map[string]bool{"written": err == nil}
	case "terminal_send_key":
		var data string
		data, err = mcp.TerminalKeyData(a.Key)
		if err == nil {
			err = b.Tasks.TerminalWrite(a.Epoch, ai, a.TerminalID, data)
		}
		out = map[string]bool{"written": err == nil}
	case "terminal_resize":
		err = b.Tasks.TerminalResize(a.Epoch, ai, a.TerminalID, a.Cols, a.Rows)
		out = map[string]bool{"resized": err == nil}
	case "terminal_close":
		err = b.Tasks.TerminalClose(a.Epoch, ai, a.TerminalID)
		out = map[string]bool{"closed": err == nil}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	json.NewEncoder(w).Encode(out)
}
