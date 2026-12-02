package remote

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/tailscale/tailcat"
	"pairshell/internal/transport"
	"tailscale.com/types/key"
)

// The address contains a WireGuard PSK. Encrypt it separately from the signal
// MAC so the coordinator cannot learn the tunnel admission secret.
func (c *coordinator) tailcatCipher() cipher.AEAD {
	k := sha256.Sum256(append([]byte("PairShell tailcat descriptor v1\x00"), c.secret...))
	block, _ := aes.NewCipher(k[:])
	aead, _ := cipher.NewGCM(block)
	return aead
}
func (c *coordinator) sealTailcat(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	a := c.tailcatCipher()
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return a.Seal(nonce, nonce, b, []byte(c.id)), nil
}
func (c *coordinator) openTailcat(b []byte, v any) error {
	a := c.tailcatCipher()
	if len(b) < a.NonceSize() {
		return errors.New("invalid tailcat descriptor")
	}
	plain, err := a.Open(nil, b[:a.NonceSize()], b[a.NonceSize():], []byte(c.id))
	if err != nil {
		return errors.New("invalid tailcat descriptor")
	}
	return json.Unmarshal(plain, v)
}
func (c *coordinator) sendTailcat(ctx context.Context, kind string, v any) error {
	b, err := c.sealTailcat(v)
	if err != nil {
		return err
	}
	return c.send(ctx, kind, b)
}

type tailcatOffer struct {
	Address tailcat.Addr
	Port    uint16
}
type tailcatClient struct{ Key key.NodePublic }

func (o tailcatOffer) validate() error {
	if o.Port == 0 {
		return errors.New("invalid tailcat port")
	}
	info, err := tailcat.ParseAddr(o.Address)
	if err != nil || info.ServerPublic.IsZero() || info.ServerDiscoPublic.IsZero() || info.PresharedKey.IsZero() {
		return errors.New("invalid tailcat address")
	}
	return nil
}

// connect uses a single reliable TCP stream over WireGuard. Magicsock
// maintains the UDP/DERP path underneath it, without replaying SSH commands.
func (a *tailcatAttempt) connect(ctx context.Context) (net.Conn, func(), error) {
	c := a.c
	setup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	networkLog := c.networkLogger()
	mapURL := os.Getenv("PAIRSHELL_DERP_MAP_URL")
	var stream net.Conn
	var monitorClient *tailcat.Client
	var monitorServer *tailcat.Server
	var serverPeer key.NodePublic
	var closeBackend func()
	var err error
	if c.role == "merchant" {
		private := key.NewNode()
		if err = c.sendTailcat(setup, "tailcat-client", tailcatClient{private.Public()}); err != nil {
			return nil, nil, setupSignalError(err)
		}
		var offer tailcatOffer
		if err = a.receiveTailcat(setup, "tailcat-offer", &offer); err != nil {
			return nil, nil, setupSignalError(err)
		}
		if err := offer.validate(); err != nil {
			return nil, nil, err
		}
		client := &tailcat.Client{Server: offer.Address, Key: private, DERPMapURL: mapURL, Logf: networkLog, EnableDiscoveryDebug: c.hasNetworkObserver()}
		stream, err = client.DialTCPPort(setup, offer.Port)
		closeBackend = func() { client.Close() }
		if err == nil {
			monitorClient = client
		}
	} else {
		var peer tailcatClient
		if err = a.receiveTailcat(setup, "tailcat-client", &peer); err != nil {
			return nil, nil, setupSignalError(err)
		}
		if peer.Key.IsZero() {
			return nil, nil, errors.New("invalid tailcat client")
		}
		server := &tailcat.Server{DERPMapURL: mapURL, Logf: networkLog, EnableDiscoveryDebug: c.hasNetworkObserver(), AllowClient: func(k key.NodePublic) bool { return k == peer.Key }}
		closeBackend = func() { server.Close() }
		var ln net.Listener
		ln, err = server.Listen(setup, "tcp", ":0")
		if err == nil {
			defer ln.Close()
			offer := tailcatOffer{server.TailcatAddr(), uint16(ln.Addr().(*net.TCPAddr).Port)}
			err = c.sendTailcat(setup, "tailcat-offer", offer)
			if err != nil {
				closeBackend()
				return nil, nil, setupSignalError(err)
			}
			stream, err = ln.(tailcat.ContextListener).AcceptContext(setup)
			if err == nil {
				monitorServer, serverPeer = server, peer.Key
			}
		}
	}
	if err != nil {
		closeBackend()
		return nil, nil, fmt.Errorf("%w: %v", errTailcatUnavailable, err)
	}
	lifetime, stop := context.WithCancel(ctx)
	var once sync.Once
	cleanup := func() { once.Do(func() { stop(); stream.Close(); closeBackend() }) }
	if monitorClient != nil {
		reporter := newTailcatRoute()
		c.route.Store(&routeSource{reporter})
		go reporter.monitor(lifetime, monitorClient, c.networkProbeRecorder(lifetime))
	}
	if monitorServer != nil {
		go c.monitorTailcatServer(lifetime, monitorServer, serverPeer)
	}
	go func() { <-lifetime.Done(); cleanup() }()
	return stream, cleanup, nil
}

type tailcatRoute struct {
	mu     sync.RWMutex
	status transport.RouteStatus
}

func newTailcatRoute() *tailcatRoute {
	return &tailcatRoute{status: transport.RouteStatus{Selected: "connecting"}}
}
func (r *tailcatRoute) RouteStatus() transport.RouteStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.status
}
func (r *tailcatRoute) monitor(ctx context.Context, client *tailcat.Client, observe func(map[string]any)) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		result, err := client.DiscoPing(probe)
		cancel()
		if observe != nil {
			observe(probeNetworkDetails(result, err))
		}
		s := transport.RouteStatus{Selected: "connecting"}
		if err == nil {
			s.RTTMillis = int64(result.LatencySeconds * 1000)
			if result.Endpoint != "" {
				s.Selected = "direct"
				s.Direct = transport.PathStatus{Available: true, RTTMillis: s.RTTMillis}
			} else if result.DERPRegionID != 0 {
				s.Selected = "relay"
				s.Relay = transport.PathStatus{Available: true, RTTMillis: s.RTTMillis}
			}
		}
		r.mu.Lock()
		r.status = s
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
