package mcp

import (
	"context"
	"errors"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"strings"
	"unicode/utf8"
)

type TerminalOpen struct {
	Epoch uint64 `json:"authorization_epoch,omitempty"`
	Shell string `json:"shell,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
	Cols  uint32 `json:"cols,omitempty"`
	Rows  uint32 `json:"rows,omitempty"`
}
type TerminalID struct {
	Epoch      uint64 `json:"authorization_epoch,omitempty"`
	TerminalID string `json:"terminal_id"`
}
type TerminalWrite struct {
	Epoch      uint64 `json:"authorization_epoch,omitempty"`
	TerminalID string `json:"terminal_id"`
	Data       string `json:"data"`
}
type TerminalRead struct {
	Epoch      uint64 `json:"authorization_epoch,omitempty"`
	TerminalID string `json:"terminal_id"`
	After      uint64 `json:"after,omitempty"`
}
type TerminalResize struct {
	Epoch      uint64 `json:"authorization_epoch,omitempty"`
	TerminalID string `json:"terminal_id"`
	Cols       uint32 `json:"cols"`
	Rows       uint32 `json:"rows"`
}
type TerminalKey struct {
	Epoch      uint64 `json:"authorization_epoch,omitempty"`
	TerminalID string `json:"terminal_id"`
	Key        string `json:"key"`
}

func validTerminalID(id string) error {
	if id == "" || len(id) > 128 || strings.ContainsAny(id, "\r\n\x00") {
		return errors.New("invalid terminal_id")
	}
	return nil
}

// TerminalKeyData is shared by CLI validation and the customer bridge. Input
// remains literal UTF-8; only these named keys are translated to control bytes.
func TerminalKeyData(key string) (string, error) {
	keys := map[string]string{"Enter": "\r", "Tab": "\t", "Backspace": "\x7f", "Escape": "\x1b", "Ctrl+C": "\x03", "Ctrl+D": "\x04", "Ctrl+Z": "\x1a", "Ctrl+L": "\x0c", "Up": "\x1b[A", "Down": "\x1b[B", "Right": "\x1b[C", "Left": "\x1b[D", "Home": "\x1b[H", "End": "\x1b[F", "Delete": "\x1b[3~"}
	data, ok := keys[key]
	if !ok {
		return "", errors.New("unsupported terminal key")
	}
	return data, nil
}

func addTerminalTools(s *sdk.Server, b *bridge) {
	add[TerminalOpen](s, b, "terminal_open", "Open a persistent remote terminal, visible live to the customer. Keep terminal_id for later calls; cwd is its initial directory. Omit shell to use the remote default. Never retry automatically after disconnect.", func(a TerminalOpen) error {
		if (a.Cols != 0 && (a.Cols < 2 || a.Cols > 1000)) || a.Rows > 1000 {
			return errors.New("invalid terminal dimensions")
		}
		if len(a.Shell) > 1024 || len(a.Cwd) > 4096 {
			return errors.New("terminal shell or cwd too long")
		}
		return nil
	})
	add[Empty](s, b, "terminal_list", "List this session's persistent remote terminals, including retained closed terminals.", nil)
	add[TerminalRead](s, b, "terminal_read", "Read one terminal's PTY display events after its sequence cursor. Output data is base64. Store cursor for the next read; truncated means earlier display history expired. Output is not a command-completion signal.", func(a TerminalRead) error { return validTerminalID(a.TerminalID) })
	add[TerminalWrite](s, b, "terminal_write", "Type literal UTF-8 into a persistent remote terminal. Include carriage return to execute a command, or send Enter separately. Customer sees normal PTY echo; secret input stays hidden when echo is disabled. Never replay input after a timeout or disconnect.", func(a TerminalWrite) error {
		if e := validTerminalID(a.TerminalID); e != nil {
			return e
		}
		if len(a.Data) == 0 || len(a.Data) > 16384 || !utf8.ValidString(a.Data) {
			return errors.New("terminal data must be 1..16384 UTF-8 bytes")
		}
		return nil
	})
	add[TerminalKey](s, b, "terminal_send_key", "Send Enter, Tab, Backspace, Escape, Ctrl+C, Ctrl+D, Ctrl+Z, Ctrl+L, Up, Down, Left, Right, Home, End or Delete to one remote terminal. Never retry input automatically.", func(a TerminalKey) error {
		if e := validTerminalID(a.TerminalID); e != nil {
			return e
		}
		_, e := TerminalKeyData(a.Key)
		return e
	})
	add[TerminalResize](s, b, "terminal_resize", "Resize one persistent terminal and its customer's read-only mirror.", func(a TerminalResize) error {
		if e := validTerminalID(a.TerminalID); e != nil {
			return e
		}
		if a.Cols < 2 || a.Cols > 1000 || a.Rows < 1 || a.Rows > 1000 {
			return errors.New("invalid terminal dimensions")
		}
		return nil
	})
	add[TerminalID](s, b, "terminal_close", "Close one persistent remote terminal. Closing a terminal does not undo completed commands.", func(a TerminalID) error { return validTerminalID(a.TerminalID) })
}

// CallSession shares the exact protected loopback-reference transport used by
// MCP with the machine-readable CLI. It never selects a remote target itself.
func CallSession(ctx context.Context, referencePath, name string, args any) (string, error) {
	switch name {
	case "terminal_open", "terminal_list", "terminal_read", "terminal_write", "terminal_send_key", "terminal_resize", "terminal_close":
	default:
		return "", errors.New("unknown terminal operation")
	}
	b, e := load(referencePath)
	if e != nil {
		return "", e
	}
	return b.call(ctx, name, args)
}
