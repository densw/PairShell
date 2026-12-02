package remote

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxNetworkEvents      = 128
	maxNetworkBatch       = 8
	maxNetworkPayload     = 64 << 10
	maxLocalNetworkEvents = 256
)

type networkEventQueue struct {
	mu           sync.Mutex
	once         sync.Once
	items        []ConnectionEvent
	dropped      int
	recorderOnce sync.Once
	local        chan ConnectionEvent
	localDropped int
	localStopped bool
}

// recordNetworkEvent only accepts structured network observations. It never
// mutates the connection failure state or publishes invitation/tunnel secrets.
func (c *coordinator) recordNetworkEvent(stage, message string, details map[string]any) {
	if c.diagnostics == nil || c.diagnostics.record == nil || !validNetworkStage(stage) {
		return
	}
	copyDetails, err := copyNetworkDetails(details)
	if err != nil {
		return
	}
	if copyDetails == nil {
		copyDetails = map[string]any{}
	}
	copyDetails["session_id"] = c.id
	if copyDetails, err = copyNetworkDetails(copyDetails); err != nil {
		return
	}
	mode := c.transportMode
	if mode == "" {
		mode = c.diagnosticMode()
	}
	event := ConnectionEvent{At: time.Now().UTC(), Stage: stage, Backend: "network", Mode: mode, Role: c.role, Message: networkText(message, 512), Details: copyDetails}
	// Observer and buffer receive separate copies so an observer cannot alter
	// the data later encrypted for the peer.
	c.networkEvents.mu.Lock()
	if len(c.networkEvents.items) >= maxNetworkEvents {
		copy(c.networkEvents.items, c.networkEvents.items[1:])
		c.networkEvents.items = c.networkEvents.items[:maxNetworkEvents-1]
		c.networkEvents.dropped++
	}
	c.networkEvents.items = append(c.networkEvents.items, event)
	c.networkEvents.mu.Unlock()
	local := event
	local.Details, _ = copyNetworkDetails(event.Details)
	c.dispatchNetworkEvent(local)
}

// startNetworkEventRecorder keeps disk-backed observers off tailcat/magicsock
// logging callbacks. One session-owned worker handles a bounded local queue.
func (c *coordinator) startNetworkEventRecorder(ctx context.Context) {
	if c.diagnostics == nil || c.diagnostics.record == nil {
		return
	}
	c.networkEvents.recorderOnce.Do(func() {
		queue := make(chan ConnectionEvent, maxLocalNetworkEvents)
		c.networkEvents.mu.Lock()
		c.networkEvents.local = queue
		c.networkEvents.mu.Unlock()
		go func() {
			for {
				select {
				case event := <-queue:
					c.diagnostics.record(event)
					c.recordNetworkDrops()
				case <-ctx.Done():
					// Stop producers before draining, so the remaining work is
					// strictly bounded by the channel capacity.
					c.networkEvents.mu.Lock()
					c.networkEvents.localStopped = true
					c.networkEvents.mu.Unlock()
					for {
						select {
						case event := <-queue:
							c.diagnostics.record(event)
						default:
							c.recordNetworkDrops()
							return
						}
					}
				}
			}
		}()
	})
}

func (c *coordinator) dispatchNetworkEvent(event ConnectionEvent) {
	c.networkEvents.mu.Lock()
	if c.networkEvents.local == nil {
		c.networkEvents.mu.Unlock()
		// Bare coordinators used by protocol tests can record synchronously.
		c.diagnostics.record(event)
		return
	}
	if !c.networkEvents.localStopped {
		select {
		case c.networkEvents.local <- event:
		default:
			c.networkEvents.localDropped++
		}
	}
	c.networkEvents.mu.Unlock()
}

func (c *coordinator) recordNetworkDrops() {
	c.networkEvents.mu.Lock()
	count := c.networkEvents.localDropped
	c.networkEvents.localDropped = 0
	c.networkEvents.mu.Unlock()
	if count > 0 {
		c.diagnostics.record(ConnectionEvent{At: time.Now().UTC(), Stage: "network.observation.truncated", Backend: "network", Mode: c.transportMode, Role: c.role, Message: "网络观测事件过密，部分本机记录已截断", Details: map[string]any{"session_id": c.id, "dropped_events": count}})
	}
}

func validNetworkStage(stage string) bool {
	if !strings.HasPrefix(stage, "network.") || len(stage) <= len("network.") || len(stage) > 96 {
		return false
	}
	for _, char := range stage {
		if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '.' || char == '_' || char == '-') {
			return false
		}
	}
	return true
}

func networkText(value string, limit int) string {
	value = strings.ToValidUTF8(value, "�")
	if len(value) > limit {
		value = value[:limit]
		for !utf8.ValidString(value) {
			value = value[:len(value)-1]
		}
	}
	return value
}

func copyNetworkDetails(details map[string]any) (map[string]any, error) {
	if details == nil {
		return nil, nil
	}
	data, err := json.Marshal(details)
	if err != nil || len(data) > 4096 {
		return nil, errors.New("invalid network diagnostic details")
	}
	var copy map[string]any
	if json.Unmarshal(data, &copy) != nil || !safeNetworkDetails(copy) {
		return nil, errors.New("invalid network diagnostic details")
	}
	return copy, nil
}

func safeNetworkDetails(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, item := range value {
			if len(key) > 96 {
				return false
			}
			lower := strings.ToLower(key)
			for _, secret := range []string{"secret", "password", "credential", "descriptor", "invite", "token", "authorization", "psk", "sdp", "key"} {
				if strings.Contains(lower, secret) {
					return false
				}
			}
			if !safeNetworkDetails(item) {
				return false
			}
		}
	case []any:
		for _, item := range value {
			if !safeNetworkDetails(item) {
				return false
			}
		}
	case string:
		return utf8.ValidString(value) && len(value) <= 1024
	}
	return true
}

func (c *coordinator) networkCipher() cipher.AEAD {
	key := sha256.Sum256(append([]byte("PairShell network telemetry v1\x00"), c.secret...))
	block, _ := aes.NewCipher(key[:])
	aead, _ := cipher.NewGCM(block)
	return aead
}

func (c *coordinator) sealNetworkEvents(events []ConnectionEvent) ([]byte, error) {
	if len(events) == 0 || len(events) > maxNetworkBatch {
		return nil, errors.New("invalid network diagnostic batch")
	}
	data, err := json.Marshal(events)
	if err != nil || len(data) > maxNetworkPayload {
		return nil, errors.New("invalid network diagnostic payload")
	}
	a := c.networkCipher()
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return a.Seal(nonce, nonce, data, []byte(c.id)), nil
}

func (c *coordinator) openNetworkEvents(encrypted []byte) ([]ConnectionEvent, error) {
	a := c.networkCipher()
	if len(encrypted) < a.NonceSize()+a.Overhead() || len(encrypted) > maxNetworkPayload+a.NonceSize()+a.Overhead() {
		return nil, errors.New("invalid encrypted network diagnostics")
	}
	data, err := a.Open(nil, encrypted[:a.NonceSize()], encrypted[a.NonceSize():], []byte(c.id))
	if err != nil {
		return nil, errors.New("invalid encrypted network diagnostics")
	}
	var events []ConnectionEvent
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var extra any
	if dec.Decode(&events) != nil || dec.Decode(&extra) != io.EOF || len(events) == 0 || len(events) > maxNetworkBatch {
		return nil, errors.New("invalid network diagnostic batch")
	}
	for i := range events {
		event := &events[i]
		if !validNetworkStage(event.Stage) || event.At.IsZero() || !utf8.ValidString(event.Message) || len(event.Message) > 512 || event.Error != "" || event.Backend != "network" {
			return nil, errors.New("invalid network diagnostic event")
		}
		copy, err := copyNetworkDetails(event.Details)
		if err != nil {
			return nil, err
		}
		if copy == nil {
			copy = map[string]any{}
		}
		copy["session_id"] = c.id
		event.Details = copy
		event.Role = c.auth.PeerRole
		event.Peer = true
		event.Mode = c.transportMode
		if event.Mode == "" {
			event.Mode = c.diagnosticMode()
		}
	}
	return events, nil
}

func (c *coordinator) popNetworkEvents() []ConnectionEvent {
	c.networkEvents.mu.Lock()
	defer c.networkEvents.mu.Unlock()
	count := min(len(c.networkEvents.items), maxNetworkBatch)
	if count == 0 {
		return nil
	}
	batch := append([]ConnectionEvent(nil), c.networkEvents.items[:count]...)
	c.networkEvents.items = c.networkEvents.items[count:]
	if c.networkEvents.dropped > 0 {
		batch[0].Details, _ = copyNetworkDetails(batch[0].Details)
		if batch[0].Details == nil {
			batch[0].Details = map[string]any{}
		}
		batch[0].Details["outgoing_events_dropped"] = c.networkEvents.dropped
		c.networkEvents.dropped = 0
	}
	return batch
}

// startDiagnosticExchange runs only after authenticated pairing, consent and
// transport setup. It owns the post-setup signal receiver; failure only stops
// telemetry exchange, never the SSH connection or its authorization lifetime.
func (c *coordinator) startDiagnosticExchange(ctx context.Context) {
	if c.diagnostics == nil || c.diagnostics.record == nil {
		return
	}
	if !c.peerNetworkTelemetry {
		c.recordNetworkEvent("network.exchange.disabled", "对端未启用双方网络诊断，请更新两端客户端并使用诊断页面连接", map[string]any{"reason": "peer_telemetry_unavailable"})
		return
	}
	c.networkEvents.once.Do(func() {
		lifetime, stop := context.WithCancel(ctx)
		go func() {
			defer stop()
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				if batch := c.popNetworkEvents(); len(batch) > 0 {
					payload, err := c.sealNetworkEvents(batch)
					if err == nil {
						sendCtx, cancel := context.WithTimeout(lifetime, 4*time.Second)
						err = c.send(sendCtx, "network-diagnostics", payload)
						cancel()
					}
					if err != nil {
						c.networkExchangeFailure(lifetime)
						return
					}
				}
				select {
				case <-lifetime.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		go func() {
			defer stop()
			for {
				pollCtx, cancel := context.WithTimeout(lifetime, 4*time.Second)
				signal, err := c.receiveSignal(pollCtx)
				cancel()
				if lifetime.Err() != nil {
					return
				}
				if errors.Is(err, context.DeadlineExceeded) {
					continue
				}
				if err != nil || signal.Type != "network-diagnostics" {
					c.networkExchangeFailure(lifetime)
					return
				}
				var encrypted []byte
				if json.Unmarshal(signal.Payload, &encrypted) != nil {
					c.networkExchangeFailure(lifetime)
					return
				}
				events, err := c.openNetworkEvents(encrypted)
				if err != nil {
					c.networkExchangeFailure(lifetime)
					return
				}
				for _, event := range events {
					c.dispatchNetworkEvent(event)
				}
			}
		}()
	})
}

func (c *coordinator) networkExchangeFailure(ctx context.Context) {
	if ctx.Err() != nil || c.diagnostics == nil || c.diagnostics.record == nil {
		return
	}
	c.dispatchNetworkEvent(ConnectionEvent{At: time.Now().UTC(), Stage: "network.exchange.failure", Backend: "network", Mode: c.transportMode, Role: c.role, Message: "双方网络诊断交换已停止，当前协助连接继续", Error: "network diagnostic exchange failed", Details: map[string]any{"session_id": c.id}})
}
