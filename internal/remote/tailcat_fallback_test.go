package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"pairshell/internal/pairing"
	"pairshell/internal/server"
	"pairshell/internal/transport"
	"tailscale.com/types/key"
)

func TestPairDefaultTailcatFallbackSSH(t *testing.T) {
	t.Setenv("PAIRSHELL_TRANSPORT", "")
	var attempts atomic.Int32
	maps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Write([]byte(`{"Regions":`))
	}))
	defer maps.Close()
	t.Setenv("PAIRSHELL_DERP_MAP_URL", maps.URL)
	testPairSSH(t, func(m *Merchant) {
		if !m.c.useTailcat || attempts.Load() == 0 {
			t.Fatal("default did not attempt tailcat before falling back")
		}
		route := m.c.route.Load()
		if route == nil {
			t.Fatal("no route after fallback")
		}
		if _, ok := route.reporter.(*transport.Conn); !ok {
			t.Fatalf("fallback did not use WebRTC: %T", route.reporter)
		}
	})
}

// These queues contain real signed signals, including the role/session/epoch
// binding used by the coordinator. Invalid setup messages must never be turned
// into a request to try a different transport.
func queuedTailcatAttempt(t *testing.T, kind string, value any) *tailcatAttempt {
	t.Helper()
	secret := bytes.Repeat([]byte{3}, 32)
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	signal := pairing.Signal{Version: 1, SessionID: "test", Role: "customer", Epoch: 1, Sequence: 1, Type: kind, Payload: payload}
	mac, err := pairing.SignSignal(secret, signal)
	if err != nil {
		t.Fatal(err)
	}
	return &tailcatAttempt{c: &coordinator{
		id: "test", role: "merchant", secret: secret,
		auth:  pairing.SignalAuthenticator{Secret: secret, SessionID: "test", PeerRole: "customer", Epoch: 1},
		queue: []envelope{{Signal: signal, MAC: mac}},
	}}
}

func TestTailcatFallbackRejectsInvalidSetupSignals(t *testing.T) {
	for _, tt := range []struct {
		name, kind string
		value      any
		tamperMAC  bool
	}{
		{"invalid result", "tailcat-result", tailcatResult{Outcome: "unknown"}, false},
		{"premature readiness", "tailcat-result", tailcatResult{Outcome: "ready"}, false},
		{"peer abort", "tailcat-result", tailcatResult{Outcome: "abort"}, false},
		{"wrong phase", "candidate-answers", []string{}, false},
		{"invalid ciphertext", "tailcat-offer", []byte("tampered"), false},
		{"forged fallback", "tailcat-result", tailcatResult{Outcome: "fallback"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := queuedTailcatAttempt(t, tt.kind, tt.value)
			if tt.tamperMAC {
				a.c.queue[0].MAC[0] ^= 1
			}
			var offer tailcatOffer
			err := a.receiveTailcat(context.Background(), "tailcat-offer", &offer)
			if err == nil || errors.Is(err, errTailcatUnavailable) {
				t.Fatalf("invalid signal allowed fallback or success: %v", err)
			}
		})
	}
}

func TestTailcatAuthenticatedPeerFallback(t *testing.T) {
	a := queuedTailcatAttempt(t, "tailcat-result", tailcatResult{Outcome: "fallback"})
	var offer tailcatOffer
	if err := a.receiveTailcat(context.Background(), "tailcat-offer", &offer); !errors.Is(err, errTailcatUnavailable) {
		t.Fatalf("authenticated peer fallback: %v", err)
	}
	if a.peerResult == nil || a.peerResult.Outcome != "fallback" {
		t.Fatal("peer outcome was consumed without recording it")
	}
}

func TestTailcatFallbackRejectsDuplicateDescriptor(t *testing.T) {
	a := queuedTailcatAttempt(t, "tailcat-result", tailcatResult{Outcome: "fallback"})
	encrypted, err := a.c.sealTailcat(tailcatOffer{Port: 1234})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(encrypted)
	signal := pairing.Signal{Type: "tailcat-offer", Payload: payload}
	var offer tailcatOffer
	if err := a.decodeDescriptor(signal, "tailcat-offer", &offer); err != nil || offer.Port != 1234 {
		t.Fatalf("valid descriptor: %+v %v", offer, err)
	}
	if err := a.decodeDescriptor(signal, "tailcat-offer", &offer); err == nil {
		t.Fatal("duplicate descriptor accepted")
	}
}

func TestTailcatFallbackCancellationDoesNotStartWebRTC(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Error("cancelled setup contacted coordinator")
	}))
	defer srv.Close()
	c := &coordinator{id: "room", role: "customer", secret: bytes.Repeat([]byte{1}, 32), useTailcat: true, base: srv.URL, client: srv.Client()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := c.openTransport(ctx, func() { t.Error("fallback was started") })
	if !errors.Is(err, context.Canceled) || requests.Load() != 0 {
		t.Fatalf("cancelled setup: %v, requests=%d", err, requests.Load())
	}
}

func TestDefaultTailcatNegotiatesWebRTCWithLegacyPeer(t *testing.T) {
	for _, legacyTransport := range []string{"", "tailcat-v1"} {
		t.Run("legacy-"+legacyTransport, func(t *testing.T) {
			t.Setenv("PAIRSHELL_TRANSPORT", "")
			rooms := server.New(server.Config{CreateToken: "deploy"})
			srv := httptest.NewTLSServer(rooms)
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			m, err := Create(ctx, srv.URL, "deploy", srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			pub, private, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			token := base64.RawURLEncoding.EncodeToString(m.Invite.Join)
			if err := rooms.Claim(m.Invite.SessionID, token, base64.RawURLEncoding.EncodeToString(pub)); err != nil {
				t.Fatal(err)
			}
			legacy := &coordinator{base: srv.URL, id: m.Invite.SessionID, role: "customer", token: token, secret: m.Invite.Secret, client: srv.Client(), auth: pairing.SignalAuthenticator{Secret: m.Invite.Secret, SessionID: m.Invite.SessionID, PeerRole: "merchant", Epoch: 1}}
			done := make(chan error, 1)
			go func() {
				_, err := m.c.handshake(ctx, m.Invite, m.key)
				done <- err
			}()
			challenge := bytes.Repeat([]byte{7}, 32)
			if err := legacy.send(ctx, "hello", hello{Key: pub, Challenge: challenge, VerificationVersion: verificationVersion, Transport: legacyTransport}); err != nil {
				t.Fatal(err)
			}
			var current hello
			if err := legacy.receive(ctx, "hello", &current); err != nil {
				t.Fatal(err)
			}
			if current.Transport != "tailcat-v2" {
				t.Fatalf("default capability: %q", current.Transport)
			}
			tr := pairing.Transcript{Version: 1, SessionID: m.Invite.SessionID, MerchantKey: m.Invite.MerchantKey, CustomerKey: pub, MerchantChallenge: current.Challenge, CustomerChallenge: challenge, Expires: m.Invite.Expires, Capabilities: "terminal,tasks,file_read,file_write;explicit-consent"}
			proof, err := pairing.Authenticate(m.Invite.Secret, private, "customer", tr)
			if err != nil {
				t.Fatal(err)
			}
			if err := legacy.send(ctx, "proof", proof); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("mixed-version handshake timed out")
			}
			if m.c.useTailcat || current.Transport == legacyTransport {
				t.Fatal("mixed-version endpoints would disagree on transport")
			}
		})
	}
}

func TestTailcatPeerFallbackRejectsLocallySuccessfulTunnel(t *testing.T) {
	mapURL, _ := localDERPMap(t)
	t.Setenv("PAIRSHELL_DERP_MAP_URL", mapURL)
	rooms := server.New(server.Config{CreateToken: "deploy"})
	srv := httptest.NewTLSServer(rooms)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m, err := Create(ctx, srv.URL, "deploy", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	token := base64.RawURLEncoding.EncodeToString(m.Invite.Join)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := rooms.Claim(m.Invite.SessionID, token, base64.RawURLEncoding.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	customer := &coordinator{base: srv.URL, id: m.Invite.SessionID, role: "customer", token: token, secret: m.Invite.Secret, client: srv.Client(), auth: pairing.SignalAuthenticator{Secret: m.Invite.Secret, SessionID: m.Invite.SessionID, PeerRole: "merchant", Epoch: 1}}
	done := make(chan error, 1)
	go func() {
		// The peer finishes the TCP setup but declines it at the outcome
		// barrier, reproducing a failure just after the local dial succeeds.
		a := &tailcatAttempt{c: customer}
		_, cleanup, err := a.connect(ctx)
		if err != nil {
			done <- err
			return
		}
		defer cleanup()
		if err := customer.send(ctx, "tailcat-result", tailcatResult{Outcome: "fallback"}); err != nil {
			done <- err
			return
		}
		var result tailcatResult
		if err := customer.receive(ctx, "tailcat-result", &result); err != nil {
			done <- err
			return
		}
		if result.Outcome != "ready" {
			done <- errors.New("merchant did not finish local setup")
			return
		}
		done <- nil
	}()
	stream, cleanup, err := m.c.tailcatStream(ctx)
	if cleanup != nil {
		cleanup()
	}
	if stream != nil || !errors.Is(err, errTailcatUnavailable) {
		t.Fatalf("peer failure returned a usable stream: %v %v", stream, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("peer cleanup was not completed")
	}
}

func TestTailcatFallbackBarrierDrainsLateDescriptorBeforeWebRTC(t *testing.T) {
	for _, malformed := range []bool{false, true} {
		t.Run(map[bool]string{false: "valid", true: "tampered"}[malformed], func(t *testing.T) {
			outcomes := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/signal" {
					t.Errorf("barrier polled beyond its pending result: %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var request struct{ Data envelope }
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				var result tailcatResult
				if err := json.Unmarshal(request.Data.Signal.Payload, &result); err != nil {
					t.Error(err)
				}
				outcomes <- result.Outcome
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			secret := bytes.Repeat([]byte{4}, 32)
			c := &coordinator{base: srv.URL, id: "late", role: "customer", secret: secret, client: srv.Client(), auth: pairing.SignalAuthenticator{Secret: secret, SessionID: "late", PeerRole: "merchant", Epoch: 1}}
			client := tailcatClient{Key: key.NewNode().Public()}
			encrypted, err := c.sealTailcat(client)
			if err != nil {
				t.Fatal(err)
			}
			if malformed {
				encrypted[len(encrypted)-1] ^= 1
			}
			for i, message := range []struct {
				kind  string
				value any
			}{{"tailcat-client", encrypted}, {"tailcat-result", tailcatResult{Outcome: "fallback"}}, {"candidate-offers", []candidateDescription{}}} {
				payload, _ := json.Marshal(message.value)
				signal := pairing.Signal{Version: 1, SessionID: c.id, Role: "merchant", Epoch: 1, Sequence: uint64(i + 1), Type: message.kind, Payload: payload}
				mac, _ := pairing.SignSignal(secret, signal)
				c.queue = append(c.queue, envelope{Signal: signal, MAC: mac})
			}
			a := &tailcatAttempt{c: c}
			_, _, err = a.finish(context.Background(), time.Now().Add(time.Second), nil, nil, errTailcatUnavailable)
			outcome := <-outcomes
			if outcome != "fallback" {
				t.Fatalf("local outcome not sent: %q", outcome)
			}
			if malformed {
				if err == nil || errors.Is(err, errTailcatUnavailable) {
					t.Fatalf("tampered late descriptor permitted fallback: %v", err)
				}
				return
			}
			if !errors.Is(err, errTailcatUnavailable) || a.peerResult == nil {
				t.Fatalf("late descriptor prevented synchronized fallback: %v", err)
			}
			var offers []candidateDescription
			if err := c.receive(context.Background(), "candidate-offers", &offers); err != nil {
				t.Fatalf("barrier consumed or corrupted subsequent WebRTC phase: %v", err)
			}
		})
	}
}

func TestTailcatFallbackBarrierClosesLocallySuccessfulStream(t *testing.T) {
	a := queuedTailcatAttempt(t, "tailcat-result", tailcatResult{Outcome: "fallback"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	a.c.base, a.c.client = srv.URL, srv.Client()
	local, peer := net.Pipe()
	defer peer.Close()
	cleaned := 0
	stream, cleanup, err := a.finish(context.Background(), time.Now().Add(time.Second), local, func() {
		cleaned++
		local.Close()
	}, nil)
	if stream != nil || cleanup != nil || !errors.Is(err, errTailcatUnavailable) || cleaned != 1 {
		t.Fatalf("successful local setup survived peer failure: stream=%v cleanup=%v err=%v cleaned=%d", stream, cleanup != nil, err, cleaned)
	}
	peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("failed attempt leaked stream: %v", err)
	}
}

func TestTailcatInvalidOfferDoesNotFallback(t *testing.T) {
	for _, offer := range []tailcatOffer{{}, {Port: 1234, Address: "malformed-address"}} {
		t.Run(string(offer.Address), func(t *testing.T) {
			a := queuedTailcatAttempt(t, "tailcat-result", tailcatResult{Outcome: "fallback"})
			encrypted, err := a.c.sealTailcat(offer)
			if err != nil {
				t.Fatal(err)
			}
			a = queuedTailcatAttempt(t, "tailcat-offer", encrypted)
			a.c.useTailcat = true
			signals := make(chan string, 4)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/signal" {
					t.Errorf("invalid offer started another transport: %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var request struct{ Data envelope }
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if request.Data.Signal.Type == "tailcat-result" {
					var result tailcatResult
					json.Unmarshal(request.Data.Signal.Payload, &result)
					signals <- result.Outcome
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			a.c.base, a.c.client = srv.URL, srv.Client()
			_, _, err = a.c.openTransport(context.Background(), func() { t.Error("invalid offer started fallback") })
			if err == nil || errors.Is(err, errTailcatUnavailable) {
				t.Fatalf("invalid offer allowed success/fallback: %v", err)
			}
			select {
			case outcome := <-signals:
				if outcome != "abort" {
					t.Fatalf("invalid offer outcome: %q", outcome)
				}
			default:
				t.Fatal("invalid offer did not send abort")
			}
		})
	}
}
