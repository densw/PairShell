package remote

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
)

// ConnectionEvent describes a connection phase without recording session
// secrets, credential-bearing URLs, SDP, or tunnel descriptors.
type ConnectionEvent struct {
	At      time.Time      `json:"at"`
	Stage   string         `json:"stage"`
	Backend string         `json:"backend"`
	Mode    string         `json:"mode"`
	Message string         `json:"message"`
	Error   string         `json:"error,omitempty"`
	Details map[string]any `json:"details,omitempty"`
	Role    string         `json:"role,omitempty"`
	Peer    bool           `json:"peer,omitempty"`
}

type diagnosticsKey struct{}
type transportDiagnostics struct {
	mode   string
	record func(ConnectionEvent)
}

func validDiagnosticMode(mode string) bool {
	switch mode {
	case "auto", "tailcat", "webrtc", "webrtc-direct", "turn-udp", "turn-tcp", "turn-tls":
		return true
	}
	return false
}

// WithTransportDiagnostics scopes an optional transport test and event observer
// to one session. A forced mode is negotiated with the peer, and never changes
// process environment or another session's settings. The observer may be called
// concurrently and should return promptly.
func WithTransportDiagnostics(ctx context.Context, mode string, record func(ConnectionEvent)) (context.Context, error) {
	if mode == "" {
		mode = "auto"
	}
	if !validDiagnosticMode(mode) {
		return nil, fmt.Errorf("unsupported diagnostic transport mode: %q", mode)
	}
	return context.WithValue(ctx, diagnosticsKey{}, &transportDiagnostics{mode: mode, record: record}), nil
}

func (c *coordinator) captureDiagnostics(ctx context.Context) {
	if diagnostics, ok := ctx.Value(diagnosticsKey{}).(*transportDiagnostics); ok {
		c.diagnostics = diagnostics
		if c.connectionStarted.IsZero() {
			c.connectionStarted = time.Now()
		}
	}
}

func (c *coordinator) diagnosticMode() string {
	if c.diagnostics != nil {
		return c.diagnostics.mode
	}
	return "auto"
}

func (c *coordinator) recordConnection(stage, backend, message string, err error) {
	if stage == "failure" {
		c.failureRecorded = true
	}
	if c.diagnostics == nil || c.diagnostics.record == nil {
		return
	}
	mode := c.transportMode
	if mode == "" {
		mode = c.diagnosticMode()
	}
	event := ConnectionEvent{At: time.Now().UTC(), Stage: stage, Backend: backend, Mode: mode, Role: c.role, Message: message, Details: map[string]any{"requested_mode": c.diagnosticMode(), "negotiated_mode": mode}}
	if !c.connectionStarted.IsZero() {
		event.Details["elapsed_ms"] = time.Since(c.connectionStarted).Milliseconds()
	}
	if err != nil {
		// Backend errors can contain remote addresses and opaque descriptors.
		// Emit phase-specific fixed text instead of raw third-party errors.
		event.Error = message
		code := "connection_failed"
		switch {
		case errors.Is(err, context.Canceled):
			code, event.Error = "cancelled", "connection cancelled"
		case errors.Is(err, context.DeadlineExceeded):
			code, event.Error = "timeout", "connection deadline exceeded"
		case errors.Is(err, errTailcatUnavailable):
			code, event.Error = "tailcat_unavailable", "tailcat setup unavailable"
		case err.Error() == "conflicting diagnostic transport modes":
			code, event.Error = "mode_conflict", err.Error()
		case err.Error() == "peer does not support transport diagnostics; update both clients":
			code, event.Error = "peer_upgrade_required", err.Error()
		case err.Error() == "unsupported peer diagnostic transport mode":
			code, event.Error = "unsupported_peer_mode", err.Error()
		case err.Error() == "no configured turn-udp TURN endpoint with credentials" || err.Error() == "no configured turn-tcp TURN endpoint with credentials" || err.Error() == "no configured turn-tls TURN endpoint with credentials":
			code, event.Error = "turn_not_configured", err.Error()
		case strings.HasPrefix(err.Error(), "coordination rejected ("):
			code, event.Error = "coordinator_rejected", "coordinator rejected connection request"
		}
		event.Details["error_code"] = code
	}
	c.diagnostics.record(event)
}

func negotiateDiagnosticMode(local, peer hello) (string, error) {
	localMode, peerMode := local.DiagnosticMode, peer.DiagnosticMode
	if localMode == "" {
		localMode = "auto"
	}
	if peerMode == "" {
		peerMode = "auto"
	}
	if !validDiagnosticMode(localMode) || !validDiagnosticMode(peerMode) {
		return "", errors.New("unsupported peer diagnostic transport mode")
	}
	if localMode != "auto" || peerMode != "auto" {
		if local.DiagnosticVersion != 1 || peer.DiagnosticVersion != 1 {
			return "", errors.New("peer does not support transport diagnostics; update both clients")
		}
		if localMode != "auto" && peerMode != "auto" && localMode != peerMode {
			return "", errors.New("conflicting diagnostic transport modes")
		}
		if localMode != "auto" {
			return localMode, nil
		}
		return peerMode, nil
	}
	return "auto", nil
}

func diagnosticTURN(servers []webrtc.ICEServer, mode string) []webrtc.ICEServer {
	var filtered []webrtc.ICEServer
	for _, server := range servers {
		if server.Username == "" || server.Credential == nil || server.Credential == "" {
			continue
		}
		copyServer := server
		copyServer.URLs = nil
		for _, raw := range server.URLs {
			u, err := url.Parse(raw)
			if err != nil {
				continue
			}
			transport := u.Query().Get("transport")
			matches := mode == "turn-udp" && u.Scheme == "turn" && (transport == "" || transport == "udp") ||
				mode == "turn-tcp" && u.Scheme == "turn" && transport == "tcp" ||
				mode == "turn-tls" && u.Scheme == "turns" && (transport == "" || transport == "tcp")
			if matches {
				copyServer.URLs = append(copyServer.URLs, raw)
			}
		}
		if len(copyServer.URLs) > 0 {
			filtered = append(filtered, copyServer)
		}
	}
	return filtered
}

func (c *coordinator) candidateConfiguration(ctx context.Context) ([]webrtc.ICEServer, []string, error) {
	servers := c.servers(ctx)
	if strings.HasPrefix(c.transportMode, "turn-") {
		servers = diagnosticTURN(servers, c.transportMode)
		if len(servers) == 0 {
			return nil, nil, fmt.Errorf("no configured %s TURN endpoint with credentials", c.transportMode)
		}
		return servers, []string{"relay"}, nil
	}
	kinds := []string{"direct"}
	if c.transportMode != "webrtc-direct" {
		for _, server := range servers {
			for _, raw := range server.URLs {
				if strings.HasPrefix(raw, "turn:") || strings.HasPrefix(raw, "turns:") {
					return servers, []string{"direct", "relay"}, nil
				}
			}
		}
	}
	return servers, kinds, nil
}
