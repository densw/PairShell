package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"pairshell/internal/easytier"
	"pairshell/internal/pairing"
)

const (
	liveProbeChannel   = "pairshell-transport-probe"
	maxLiveProbeSignal = 128 << 10
	maxLiveProbeFrame  = 16 << 10
	// A fragmented reliable UDP bulk transfer may retransmit for several
	// seconds even when 64-byte RTT probes succeed. Keep its budget separate.
	liveProbeBulkTimeout = 15 * time.Second
)

var liveProbeModes = []string{"tailcat", "webrtc-direct", "turn-udp", "turn-tcp", "turn-tls", "easytier"}

type liveProbeHeader struct {
	Version uint32
	Mode    string
}

// A probe channel is already encrypted and mutually authenticated by pinned SSH.
// It never shares the business coordinator's signal sequence or poll receiver.
type liveProbeSignal struct {
	stream  io.ReadWriteCloser
	writeMu sync.Mutex
}
type liveProbeMessage struct {
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

func newLiveProbeSignal(stream io.ReadWriteCloser) *liveProbeSignal {
	return &liveProbeSignal{stream: stream}
}
func (s *liveProbeSignal) Send(ctx context.Context, kind string, value any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data, err := json.Marshal(liveProbeMessage{Kind: kind, Payload: payload})
	if err != nil {
		return err
	}
	if len(data) > maxLiveProbeSignal || len(kind) == 0 || len(kind) > 64 {
		return errors.New("invalid probe signal size")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	stop := context.AfterFunc(ctx, func() { s.stream.Close() })
	defer stop()
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	if _, err = io.Copy(s.stream, bytes.NewReader(append(header[:], data...))); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}
func (s *liveProbeSignal) next(ctx context.Context) (pairing.Signal, error) {
	if err := ctx.Err(); err != nil {
		return pairing.Signal{}, err
	}
	stop := context.AfterFunc(ctx, func() { s.stream.Close() })
	defer stop()
	var header [4]byte
	_, err := io.ReadFull(s.stream, header[:])
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return pairing.Signal{}, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > maxLiveProbeSignal {
		return pairing.Signal{}, errors.New("invalid probe signal size")
	}
	data := make([]byte, n)
	if _, err = io.ReadFull(s.stream, data); err != nil {
		return pairing.Signal{}, err
	}
	var frame liveProbeMessage
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&frame) != nil || len(frame.Kind) == 0 || len(frame.Kind) > 64 || len(frame.Payload) == 0 {
		return pairing.Signal{}, errors.New("invalid probe signal")
	}
	return pairing.Signal{Type: frame.Kind, Payload: frame.Payload}, nil
}
func (s *liveProbeSignal) Receive(ctx context.Context, kind string, out any) error {
	frame, err := s.next(ctx)
	if err != nil {
		return err
	}
	if frame.Type != kind {
		return errors.New("unexpected probe signal")
	}
	return json.Unmarshal(frame.Payload, out)
}

func validLiveProbeMode(mode string) bool {
	for _, m := range liveProbeModes {
		if mode == m {
			return true
		}
	}
	return false
}

func (c *coordinator) liveProbeCoordinator(mode string, signal *liveProbeSignal) *coordinator {
	material := append([]byte("PairShell live transport probe v1\x00"+c.id+"\x00"+mode+"\x00"), c.secret...)
	secret := sha256.Sum256(material)
	return &coordinator{base: c.base, token: c.token, id: c.id, role: c.role, client: c.client, secret: secret[:], transportMode: mode, probeSignal: signal}
}

func (c *coordinator) recordLiveProbe(mode, state string, details map[string]any) {
	if c.diagnostics == nil || c.diagnostics.record == nil {
		return
	}
	if details == nil {
		details = map[string]any{}
	}
	details["probe_mode"], details["state"] = mode, state
	backend := "webrtc"
	if mode == "tailcat" || mode == "easytier" {
		backend = mode
	}
	stage := "probe.state"
	if state == "connected" {
		stage = "probe.sample"
	}
	c.diagnostics.record(ConnectionEvent{At: time.Now().UTC(), Stage: stage, Backend: backend, Mode: c.transportMode, Role: c.role, Message: "独立测试通道 · " + state, Details: details})
}

func (c *coordinator) openLiveProbe(ctx context.Context, mode string, signal *liveProbeSignal) (net.Conn, func(), *coordinator, error) {
	probe := c.liveProbeCoordinator(mode, signal)
	if mode == "easytier" {
		conn, cleanup, err := easytier.Open(ctx, c.role, signal, probe.secret, c.id)
		return conn, cleanup, probe, err
	}
	if mode == "tailcat" {
		conn, cleanup, err := probe.tailcatStream(ctx)
		return conn, cleanup, probe, err
	}
	conn, peers, err := probe.candidatePaths(ctx, func() { signal.stream.Close() })
	return conn, func() { closeCandidates(peers) }, probe, err
}

// liveProbeAdmission is scoped to one consented SSH session. A mode is admitted
// at most once, regardless of whether its initial setup succeeds.
func (c *coordinator) liveProbeAdmission(ctx context.Context) func(context.Context, []byte) (func(io.ReadWriteCloser), bool) {
	var mu sync.Mutex
	used := map[string]bool{}
	return func(sshContext context.Context, extra []byte) (func(io.ReadWriteCloser), bool) {
		var header liveProbeHeader
		if len(extra) > 128 || ssh.Unmarshal(extra, &header) != nil || header.Version != 1 || !validLiveProbeMode(header.Mode) || ctx.Err() != nil || sshContext.Err() != nil {
			return nil, false
		}
		mu.Lock()
		defer mu.Unlock()
		if used[header.Mode] {
			return nil, false
		}
		used[header.Mode] = true
		return func(channel io.ReadWriteCloser) {
			lifetime, cancel := context.WithTimeout(ctx, 2*time.Hour)
			defer cancel()
			stopSSH := context.AfterFunc(sshContext, cancel)
			defer stopSSH()
			defer channel.Close()
			stop := context.AfterFunc(lifetime, func() { channel.Close() })
			defer stop()
			signal := newLiveProbeSignal(channel)
			setupTimer := time.AfterFunc(45*time.Second, cancel)
			conn, cleanup, _, err := c.openLiveProbe(lifetime, header.Mode, signal)
			setupTimer.Stop()
			if err != nil {
				return
			}
			defer cleanup()
			defer conn.Close()
			// Setup uses a bounded context, but the resulting tunnel's lifetime must
			// belong to the consented session rather than that completed setup timer.
			go func() { _, _ = signal.next(lifetime); cancel() }()
			_ = serveLiveProbeEcho(lifetime, conn)
		}, true
	}
}

func (c *coordinator) startLiveProbes(ctx context.Context, client *ssh.Client) {
	if c.diagnostics == nil || c.diagnostics.record == nil {
		return
	}
	lifetime, cancel := context.WithCancel(ctx)
	go func() { _ = client.Wait(); cancel() }()
	for _, mode := range liveProbeModes {
		mode := mode
		c.recordLiveProbe(mode, "connecting", nil)
		go c.runLiveProbe(lifetime, client, mode)
	}
}

func (c *coordinator) runLiveProbe(parent context.Context, client *ssh.Client, mode string) {
	lifetime, cancel := context.WithTimeout(parent, 2*time.Hour)
	defer cancel()
	var setupExpired atomic.Bool
	setupTimer := time.AfterFunc(45*time.Second, func() { setupExpired.Store(true); cancel() })
	defer setupTimer.Stop()
	started := time.Now()
	// Opening a channel can block if an old or broken peer never answers.
	type opened struct {
		channel  ssh.Channel
		requests <-chan *ssh.Request
		err      error
	}
	ready := make(chan opened)
	go func() {
		ch, requests, err := client.OpenChannel(liveProbeChannel, ssh.Marshal(liveProbeHeader{1, mode}))
		select {
		case ready <- opened{ch, requests, err}:
		case <-lifetime.Done():
			if ch != nil {
				ch.Close()
			}
		}
	}()
	var result opened
	select {
	case result = <-ready:
	case <-lifetime.Done():
		state, code := "stopped", "cancelled"
		if setupExpired.Load() && parent.Err() == nil {
			state, code = "error", "setup_timeout"
		}
		c.recordLiveProbe(mode, state, map[string]any{"error_code": code, "setup_ms": float64(time.Since(started).Microseconds()) / 1000, "timeouts": 0})
		return
	}
	if result.err != nil {
		c.recordLiveProbe(mode, "unavailable", map[string]any{"error_code": "peer_probe_unavailable"})
		return
	}
	defer result.channel.Close()
	go ssh.DiscardRequests(result.requests)
	stop := context.AfterFunc(lifetime, func() { result.channel.Close() })
	defer stop()
	signal := newLiveProbeSignal(result.channel)
	conn, cleanup, probe, err := c.openLiveProbe(lifetime, mode, signal)
	setupTimer.Stop()
	if err != nil {
		state, code := liveProbeFailure(lifetime, mode, err)
		if setupExpired.Load() && parent.Err() == nil {
			state, code = "error", "setup_timeout"
		}
		c.recordLiveProbe(mode, state, map[string]any{"error_code": code, "setup_ms": float64(time.Since(started).Microseconds()) / 1000, "timeouts": 0})
		return
	}
	defer cleanup()
	defer conn.Close()
	stopConn := context.AfterFunc(lifetime, func() { conn.Close() })
	defer stopConn()
	metrics := map[string]any{"setup_ms": float64(time.Since(started).Microseconds()) / 1000, "samples": 0, "attempts": 0, "timeouts": 0, "rx_bytes": 0, "tx_bytes": 0, "path": "unknown"}
	// Only synthetic echo frames cross these independent streams.
	payload := bytes.Repeat([]byte{'p'}, maxLiveProbeFrame)
	bulk := time.Now()
	for range 4 {
		if err = liveProbeExchange(conn, payload); err != nil {
			metrics["error_code"] = "probe_payload_failed"
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				metrics["timeouts"] = 1
				metrics["error_code"] = "probe_payload_timeout"
			}
			state := "error"
			if lifetime.Err() != nil {
				state = "stopped"
				metrics["error_code"] = "cancelled"
			}
			c.recordLiveProbe(mode, state, metrics)
			return
		}
	}
	if elapsed := time.Since(bulk).Seconds(); elapsed > 0 {
		metrics["echo_mib_s"] = (64.0 / 1024) / elapsed
	}
	transmitted := int64(64 << 10)
	rtts := make([]float64, 0, 60)
	count, attempts, timeouts := 0, 0, 0
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		begin := time.Now()
		attempts++
		metrics["attempts"] = attempts
		err = liveProbeExchange(conn, bytes.Repeat([]byte{'p'}, 64))
		if err != nil {
			if lifetime.Err() != nil {
				c.recordLiveProbe(mode, "stopped", metrics)
			} else {
				var timeout net.Error
				if errors.As(err, &timeout) && timeout.Timeout() {
					timeouts++
				}
				metrics["timeouts"] = timeouts
				metrics["error_code"] = "probe_read_failed"
				c.recordLiveProbe(mode, "error", metrics)
			}
			return
		}
		count++
		transmitted += 64
		rtt := float64(time.Since(begin).Microseconds()) / 1000
		if len(rtts) == 60 {
			rtts = rtts[1:]
		}
		rtts = append(rtts, rtt)
		sorted := append([]float64(nil), rtts...)
		sort.Float64s(sorted)
		median := sorted[len(sorted)/2]
		if len(sorted)%2 == 0 {
			median = (sorted[len(sorted)/2-1] + median) / 2
		}
		metrics["rtt_ms"], metrics["rtt_p50_ms"], metrics["rtt_p95_ms"] = rtt, median, sorted[(len(sorted)*95+99)/100-1]
		metrics["samples"], metrics["rx_bytes"], metrics["tx_bytes"] = count, transmitted, transmitted
		if source := probe.route.Load(); source != nil {
			route := source.reporter.RouteStatus()
			if mode == "tailcat" {
				metrics["probe_path"] = route.Selected
				metrics["path_evidence"] = "probe_response"
			} else {
				metrics["path"] = route.Selected
				metrics["path_evidence"] = "selected_test_path"
			}
		}
		copy := map[string]any{}
		for k, v := range metrics {
			copy[k] = v
		}
		c.recordLiveProbe(mode, "connected", copy)
		select {
		case <-lifetime.Done():
			c.recordLiveProbe(mode, "stopped", copy)
			return
		case <-ticker.C:
		}
	}
}

func liveProbeFailure(ctx context.Context, mode string, err error) (string, string) {
	if ctx.Err() != nil {
		return "stopped", "cancelled"
	}
	if mode == "easytier" && errors.Is(err, easytier.ErrUnavailable) {
		return "unavailable", "easytier_not_configured"
	}
	if strings.HasPrefix(mode, "turn-") && strings.Contains(err.Error(), "no configured") {
		return "unavailable", "turn_not_configured"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "error", "setup_timeout"
	}
	return "error", "probe_setup_failed"
}

func liveProbeExchange(conn net.Conn, payload []byte) error {
	if len(payload) == 0 || len(payload) > maxLiveProbeFrame {
		return errors.New("invalid probe payload size")
	}
	timeout := 5 * time.Second
	if len(payload) > 64 {
		timeout = liveProbeBulkTimeout
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	if _, err := io.Copy(conn, bytes.NewReader(append(header[:], payload...))); err != nil {
		return err
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil {
		return err
	}
	if !bytes.Equal(got, payload) {
		return errors.New("probe payload mismatch")
	}
	return nil
}

func serveLiveProbeEcho(ctx context.Context, conn net.Conn) error {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	defer conn.Close()
	var total int64
	for ctx.Err() == nil {
		if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return err
		}
		var header [4]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint32(header[:])
		if n == 0 || n > maxLiveProbeFrame {
			return fmt.Errorf("invalid probe echo frame")
		}
		total += int64(n)
		if total > 256<<20 {
			return errors.New("probe byte budget exceeded")
		}
		payload := make([]byte, n)
		if n > 64 {
			if err := conn.SetDeadline(time.Now().Add(liveProbeBulkTimeout)); err != nil {
				return err
			}
		}
		if _, err := io.ReadFull(conn, payload); err != nil {
			return err
		}
		if _, err := io.Copy(conn, bytes.NewReader(payload)); err != nil {
			return err
		}
	}
	return ctx.Err()
}
