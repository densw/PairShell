package executor

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"pairshell/internal/terminal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const maxManagedTerminals = 8
const maxRetainedTerminals = 32

// TerminalSession describes a persistent shell. Cwd is its initial directory;
// changes made inside the shell remain in that shell's process state.
type TerminalSession struct {
	TerminalID string `json:"terminal_id"`
	Shell      string `json:"shell"`
	Cwd        string `json:"cwd"`
	State      string `json:"state"`
	Cols       uint32 `json:"cols"`
	Rows       uint32 `json:"rows"`
	ExitCode   *int   `json:"exit_code,omitempty"`
}

type managedTerminal struct {
	meta      TerminalSession // protected by Manager.mu
	opMu      sync.Mutex
	p         *terminal.PTY
	closeOnce sync.Once
	feed      terminalFeed
	done      chan struct{}
}

func validManagedSize(cols, rows uint32) bool {
	return cols >= 2 && cols <= 1000 && rows >= 1 && rows <= 1000
}

func (t *managedTerminal) closePTY() {
	t.closeOnce.Do(func() {
		if t.p != nil {
			t.p.Close()
		}
	})
}

func (m *Manager) managedRecord(kind, id string, payload any) error {
	if err := m.record(kind, id, payload); err != nil {
		// Audit failure revokes all terminals rather than just one input.
		m.Close()
		return err
	}
	return nil
}

func (m *Manager) TerminalOpen(epoch uint64, ai bool, shell, cwd string, cols, rows uint32) (TerminalSession, error) {
	if !validManagedSize(cols, rows) || len(shell) > 4096 || strings.ContainsRune(shell, 0) || len(cwd) > 32768 {
		return TerminalSession{}, errors.New("invalid terminal parameters")
	}
	admission, err := m.prepareOperation(epoch, "terminal", ai)
	if err != nil {
		return TerminalSession{}, err
	}
	if shell == "" {
		shell = terminal.DefaultShell()
	}
	if cwd == "" {
		cwd = m.rootPath
	} else if !filepath.IsAbs(cwd) {
		cwd = filepath.Join(m.rootPath, cwd)
	}
	cwd, err = filepath.Abs(cwd)
	if err != nil {
		return TerminalSession{}, err
	}
	if !m.systemFilesystem {
		rel, e := filepath.Rel(m.rootPath, cwd)
		if e != nil || (rel != "." && !filepath.IsLocal(rel)) {
			return TerminalSession{}, errors.New("invalid cwd")
		}
		resolved, e := filepath.EvalSymlinks(cwd)
		if e != nil || resolved != cwd {
			return TerminalSession{}, errors.New("linked cwd denied")
		}
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return TerminalSession{}, err
	}
	if !info.IsDir() {
		return TerminalSession{}, errors.New("cwd must be directory")
	}
	var identity [18]byte
	if _, err = rand.Read(identity[:]); err != nil {
		return TerminalSession{}, err
	}
	id := base64.RawURLEncoding.EncodeToString(identity[:])
	t := &managedTerminal{meta: TerminalSession{TerminalID: id, Shell: shell, Cwd: cwd, State: "OPENING", Cols: cols, Rows: rows}, done: make(chan struct{})}
	m.mu.Lock()
	if m.closed || admission.Err() != nil {
		m.mu.Unlock()
		return TerminalSession{}, errors.New("SESSION_REVOKED")
	}
	live := 0
	for _, item := range m.managedTerminals {
		if item.meta.State == "RUNNING" || item.meta.State == "OPENING" || item.meta.State == "CLOSING" {
			live++
		}
	}
	if live >= maxManagedTerminals {
		m.mu.Unlock()
		return TerminalSession{}, errors.New("TERMINAL_SESSION_LIMIT")
	}
	if m.managedTerminals == nil {
		m.managedTerminals = make(map[string]*managedTerminal)
	}
	for len(m.managedOrder) >= maxRetainedTerminals {
		removed := false
		for i, oldID := range m.managedOrder {
			old := m.managedTerminals[oldID]
			if old.meta.State != "OPENING" && old.meta.State != "RUNNING" && old.meta.State != "CLOSING" {
				delete(m.managedTerminals, oldID)
				m.managedOrder = append(m.managedOrder[:i], m.managedOrder[i+1:]...)
				removed = true
				break
			}
		}
		if !removed {
			break
		}
	}
	m.managedTerminals[id] = t
	m.managedOrder = append(m.managedOrder, id)
	m.mu.Unlock()
	success := false
	defer func() {
		if !success {
			m.mu.Lock()
			t.meta.State = "FAILED"
			m.mu.Unlock()
			close(t.done)
		}
	}()
	if err = m.managedRecord("terminal.start", id, t.meta); err != nil {
		return TerminalSession{}, err
	}
	t.opMu.Lock()
	err = m.authorize(epoch, "terminal", ai, func() error {
		if err := m.checkOperation(admission); err != nil {
			return err
		}
		var env []string
		if m.systemFilesystem {
			env = os.Environ()
		} else {
			for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "TEMP", "TMP", "HOME", "LANG"} {
				if v, ok := os.LookupEnv(key); ok {
					env = append(env, key+"="+v)
				}
			}
		}
		p, e := terminal.Start(shell, cwd, env, int(cols), int(rows))
		if e != nil {
			return e
		}
		t.p = p
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			t.closePTY()
			return errors.New("SESSION_REVOKED")
		}
		t.meta.State = "RUNNING"
		m.mu.Unlock()
		t.feed.lifecycle("start", cols, rows)
		return nil
	})
	t.opMu.Unlock()
	if err != nil {
		return TerminalSession{}, err
	}
	m.mu.Lock()
	result := t.meta
	m.mu.Unlock()
	success = true
	go m.runManagedTerminal(t)
	return result, nil
}

func (m *Manager) runManagedTerminal(t *managedTerminal) {
	defer close(t.done)
	readDone := make(chan error, 1)
	go func() { _, err := io.Copy(managedOutputWriter{m, t}, t.p); readDone <- err }()
	type processResult struct {
		code int
		err  error
	}
	processDone := make(chan processResult, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { code, err := t.p.Wait(ctx); processDone <- processResult{code, err} }()
	closePTY := func() { t.opMu.Lock(); t.closePTY(); t.opMu.Unlock() }
	var copyErr error
	var result processResult
	select {
	case copyErr = <-readDone:
		if !expectedManagedReadClose(copyErr) {
			closePTY()
		}
		select {
		case result = <-processDone:
		case <-time.After(3 * time.Second):
			cancel()
			closePTY()
			result = <-processDone
		}
	case result = <-processDone:
		// ConPTY can keep the output pipe open after the shell has exited.
		// Give already-buffered bytes time to drain, then close to release the
		// reader. Each received output resets the quiet interval.
		quiet := time.NewTimer(150 * time.Millisecond)
		limit := time.NewTimer(3 * time.Second)
		tick := time.NewTicker(25 * time.Millisecond)
		sequence := func() uint64 { t.feed.mu.Lock(); defer t.feed.mu.Unlock(); return t.feed.next }
		last := sequence()
		draining := true
		for draining {
			select {
			case copyErr = <-readDone:
				draining = false
			case <-quiet.C:
				closePTY()
				copyErr = <-readDone
				draining = false
			case <-limit.C:
				closePTY()
				copyErr = <-readDone
				draining = false
			case <-tick.C:
				if next := sequence(); next != last {
					last = next
					if !quiet.Stop() {
						select {
						case <-quiet.C:
						default:
						}
					}
					quiet.Reset(150 * time.Millisecond)
				}
			}
		}
		quiet.Stop()
		limit.Stop()
		tick.Stop()
	}
	closePTY()
	code, waitErr := result.code, result.err
	m.mu.Lock()
	requestedClose := t.meta.State == "CLOSING"
	m.mu.Unlock()
	state := managedTerminalEndState(copyErr, waitErr, code, requestedClose)
	if err := m.managedRecord("terminal.end", t.meta.TerminalID, struct {
		Code  int    `json:"code"`
		State string `json:"state"`
	}{code, state}); err == nil {
		t.feed.lifecycle("end", 0, 0)
	} else {
		state = "FAILED"
	}
	m.mu.Lock()
	t.meta.State = state
	t.meta.ExitCode = &code
	m.mu.Unlock()
}

// PTY masters may report EIO rather than EOF when their slave exits. Keep
// process outcome separate from these expected stream shutdown errors.
func expectedManagedReadClose(err error) bool {
	return err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed) || errors.Is(err, syscall.EIO) || errors.Is(err, syscall.EPIPE) || managedPlatformReadClose(err)
}

type managedAuditError struct{ error }

func (e managedAuditError) Unwrap() error { return e.error }

func managedTerminalEndState(copyErr, waitErr error, code int, requestedClose bool) string {
	var auditErr managedAuditError
	if errors.As(copyErr, &auditErr) || !expectedManagedReadClose(copyErr) {
		return "FAILED"
	}
	if !requestedClose && (waitErr != nil || code != 0) {
		return "FAILED"
	}
	return "CLOSED"
}

type managedOutputWriter struct {
	m *Manager
	t *managedTerminal
}

func (w managedOutputWriter) Write(p []byte) (int, error) {
	if err := w.m.managedRecord("terminal.output", w.t.meta.TerminalID, struct {
		Data string `json:"data_b64"`
	}{base64.StdEncoding.EncodeToString(p)}); err != nil {
		return 0, managedAuditError{err}
	}
	w.t.feed.output(p)
	return len(p), nil
}

func (m *Manager) TerminalList() []TerminalSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]TerminalSession, 0, len(m.managedOrder))
	for _, id := range m.managedOrder {
		item := m.managedTerminals[id].meta
		if item.ExitCode != nil {
			code := *item.ExitCode
			item.ExitCode = &code
		}
		items = append(items, item)
	}
	return items
}

func (m *Manager) managedTerminal(id string) (*managedTerminal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.managedTerminals[id]
	if t == nil {
		return nil, errors.New("TERMINAL_NOT_FOUND")
	}
	return t, nil
}

func (m *Manager) TerminalRead(id string, after uint64) (TerminalView, error) {
	t, err := m.managedTerminal(id)
	if err != nil {
		return TerminalView{}, err
	}
	return t.feed.view(after), nil
}

// Input is serialized per PTY. Staged authorization invalidates input queued
// before pause/reconnect even if the session resumes before the write begins.
func (m *Manager) mutateManaged(epoch uint64, ai bool, id, kind string, payload any, fn func(*managedTerminal) error) error {
	admission, err := m.prepareOperation(epoch, "terminal", ai)
	if err != nil {
		return err
	}
	t, err := m.managedTerminal(id)
	if err != nil {
		return err
	}
	t.opMu.Lock()
	defer t.opMu.Unlock()
	m.mu.Lock()
	running := t.meta.State == "RUNNING"
	m.mu.Unlock()
	if !running {
		return errors.New("TERMINAL_CLOSED")
	}
	if err = m.managedRecord(kind, id, payload); err != nil {
		return err
	}
	return m.authorize(epoch, "terminal", ai, func() error {
		if err := m.checkOperation(admission); err != nil {
			return err
		}
		return fn(t)
	})
}

func (m *Manager) TerminalWrite(epoch uint64, ai bool, id, data string) error {
	if len(data) == 0 || len(data) > 16384 || !utf8.ValidString(data) {
		return errors.New("invalid terminal input")
	}
	var actual *int
	err := m.mutateManaged(epoch, ai, id, "terminal.input.intent", struct {
		Data string `json:"data_b64"`
	}{base64.StdEncoding.EncodeToString([]byte(data))}, func(t *managedTerminal) error {
		n, e := boundedWrite(t.p, []byte(data), 500*time.Millisecond)
		if errors.Is(e, context.DeadlineExceeded) {
			go func() { t.opMu.Lock(); t.closePTY(); t.opMu.Unlock() }()
		} else {
			actual = &n
		}
		return e
	})
	if err != nil && actual == nil {
		return err
	}
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	if logErr := m.managedRecord("terminal.input.result", id, struct {
		Written *int   `json:"written"`
		Error   string `json:"error,omitempty"`
	}{actual, errText}); logErr != nil {
		return logErr
	}
	return err
}

func (m *Manager) TerminalResize(epoch uint64, ai bool, id string, cols, rows uint32) error {
	if !validManagedSize(cols, rows) {
		return errors.New("invalid terminal dimensions")
	}
	return m.mutateManaged(epoch, ai, id, "terminal.resize", struct{ Cols, Rows uint32 }{cols, rows}, func(t *managedTerminal) error {
		if err := t.p.Resize(int(cols), int(rows)); err != nil {
			return err
		}
		m.mu.Lock()
		t.meta.Cols = cols
		t.meta.Rows = rows
		m.mu.Unlock()
		t.feed.lifecycle("resize", cols, rows)
		return nil
	})
}

func (m *Manager) TerminalClose(epoch uint64, ai bool, id string) error {
	return m.mutateManaged(epoch, ai, id, "terminal.close", struct{}{}, func(t *managedTerminal) error {
		m.mu.Lock()
		t.meta.State = "CLOSING"
		m.mu.Unlock()
		t.closePTY()
		return nil
	})
}

func (m *Manager) closeManagedTerminals() {
	m.mu.Lock()
	items := make([]*managedTerminal, 0, len(m.managedTerminals))
	for _, t := range m.managedTerminals {
		if t.meta.State == "RUNNING" {
			t.meta.State = "CLOSING"
		}
		items = append(items, t)
	}
	m.mu.Unlock()
	for _, t := range items {
		go func(t *managedTerminal) { t.opMu.Lock(); defer t.opMu.Unlock(); t.closePTY() }(t)
	}
}

// Caller holds Manager.mu.
func (m *Manager) managedTerminalsBusy() bool {
	for _, t := range m.managedTerminals {
		select {
		case <-t.done:
		default:
			return true
		}
	}
	return false
}
