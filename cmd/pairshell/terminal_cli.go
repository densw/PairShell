package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"pairshell/internal/mcp"
	"strings"
)

func runTerminalCLI(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: pairshell terminal open|list|read|write|send-key|resize|close --session <reference> [options]")
	}
	action := args[0]
	name := "terminal_" + strings.ReplaceAll(action, "-", "_")
	switch action {
	case "open", "list", "read", "write", "send-key", "resize", "close":
	default:
		return errors.New("unknown terminal action")
	}
	f := flag.NewFlagSet("terminal "+action, flag.ContinueOnError)
	ref := f.String("session", "", "protected local session reference")
	id := f.String("terminal", "", "terminal_id returned by open or list")
	epoch := f.Uint64("epoch", 0, "authorization epoch; 0 uses current authorization")
	shell := f.String("shell", "", "remote shell; empty uses the remote default")
	cwd := f.String("cwd", "", "initial remote working directory")
	cols := f.Uint("cols", 80, "terminal columns (2..1000)")
	rows := f.Uint("rows", 24, "terminal rows (1..1000)")
	after := f.Uint64("after", 0, "terminal output sequence cursor")
	data := f.String("data", "", "literal UTF-8 input; use send-key Enter to execute")
	key := f.String("key", "", "named key, e.g. Enter or Ctrl+C")
	if e := f.Parse(args[1:]); e != nil {
		return e
	}
	if *ref == "" || f.NArg() != 0 {
		return errors.New("--session is required and positional arguments are not accepted")
	}
	if action != "open" && action != "list" && (*id == "" || len(*id) > 128) {
		return errors.New("--terminal is required")
	}
	if (action == "open" || action == "resize") && (*cols < 2 || *cols > 1000 || *rows < 1 || *rows > 1000) {
		return errors.New("invalid terminal dimensions")
	}
	var a any
	switch action {
	case "open":
		a = mcp.TerminalOpen{Epoch: *epoch, Shell: *shell, Cwd: *cwd, Cols: uint32(*cols), Rows: uint32(*rows)}
	case "list":
		a = struct {
			Epoch uint64 `json:"authorization_epoch,omitempty"`
		}{*epoch}
	case "read":
		a = mcp.TerminalRead{Epoch: *epoch, TerminalID: *id, After: *after}
	case "write":
		if len(*data) == 0 || len(*data) > 16384 {
			return errors.New("--data must contain 1..16384 UTF-8 bytes")
		}
		a = mcp.TerminalWrite{Epoch: *epoch, TerminalID: *id, Data: *data}
	case "send-key":
		if _, e := mcp.TerminalKeyData(*key); e != nil {
			return e
		}
		a = mcp.TerminalKey{Epoch: *epoch, TerminalID: *id, Key: *key}
	case "resize":
		a = mcp.TerminalResize{Epoch: *epoch, TerminalID: *id, Cols: uint32(*cols), Rows: uint32(*rows)}
	case "close":
		a = mcp.TerminalID{Epoch: *epoch, TerminalID: *id}
	}
	result, e := mcp.CallSession(ctx, *ref, name, a)
	if e != nil {
		return e
	}
	_, e = fmt.Fprintln(out, strings.TrimSuffix(result, "\n"))
	return e
}
