// Package easytier runs a disposable Core/No TUN transport for synthetic probes.
// It does not install services or participate in PairShell business routing.
package easytier

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"pairshell/internal/securefile"
)

var ErrUnavailable = errors.New("easytier unavailable")

// DefaultPeers is the operator-owned discovery/relay for bundled clients.
// Release operators may override it at build time; end users need no settings.
var DefaultPeers = "tcp://167.104.165.174:11010,udp://167.104.165.174:11010"

// Signal must run inside an authenticated, confidential, parent-session-bound
// channel. Network admission keys are sent through it and must never be logged.
type Signal interface {
	Send(context.Context, string, any) error
	Receive(context.Context, string, any) error
}

type options struct {
	core        string
	peers       []string
	local       bool
	relayOnly   bool
	unavailable string
}
type capability struct {
	Available bool `json:"available"`
}
type descriptor struct {
	Network   string `json:"network"`
	Key       string `json:"key"`
	Port      int    `json:"port"`
	LocalPeer string `json:"local_peer,omitempty"`
}
type started struct {
	OK bool `json:"ok"`
}

func (d descriptor) validate() error {
	name, e1 := hex.DecodeString(d.Network)
	key, e2 := hex.DecodeString(d.Key)
	if e1 != nil || e2 != nil || len(name) != 16 || len(key) != 32 || d.Port < 1 || d.Port > 65535 {
		return errors.New("invalid EasyTier probe descriptor")
	}
	return nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func handshakeToken(secret []byte, sessionID, network, role string) []byte {
	h := hmac.New(sha256.New, secret)
	for _, value := range []string{"PairShell EasyTier probe v1", sessionID, network, role} {
		h.Write([]byte(value))
		h.Write([]byte{0})
	}
	return h.Sum(nil)
}

func parsePeers(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var peers []string
	for _, raw := range strings.Split(value, ",") {
		raw = strings.TrimSpace(raw)
		if len(raw) > 2048 || strings.ContainsAny(raw, "\r\n\x00") {
			return nil, errors.New("invalid EasyTier peer configuration")
		}
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.Hostname() == "" || u.Port() == "" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
			return nil, errors.New("invalid EasyTier peer configuration")
		}
		if u.Scheme != "tcp" && u.Scheme != "udp" && u.Scheme != "ws" && u.Scheme != "wss" {
			return nil, errors.New("unsupported EasyTier peer protocol")
		}
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("invalid EasyTier peer port")
		}
		peers = append(peers, raw)
		if len(peers) > 8 {
			return nil, errors.New("too many EasyTier peers")
		}
	}
	return peers, nil
}

func configuredOptions() (options, error) {
	core := os.Getenv("PAIRSHELL_EASYTIER_CORE")
	if core == "" {
		exe, err := os.Executable()
		if err != nil {
			return options{}, fmt.Errorf("%w: Core 未配置", ErrUnavailable)
		}
		name := "easytier-core"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		core = filepath.Join(filepath.Dir(exe), name)
	}
	peerURLs := os.Getenv("PAIRSHELL_EASYTIER_PEERS")
	if peerURLs == "" {
		peerURLs = DefaultPeers
	}
	peers, err := parsePeers(peerURLs)
	if err != nil {
		return options{}, fmt.Errorf("%w: 发现及中继节点配置无效", ErrUnavailable)
	}
	return options{core: core, peers: peers}, nil
}

// Open creates a single independent synthetic byte stream and owns its Core.
// Both peers must call Open. Their capability exchange avoids leaving the other
// endpoint waiting when only one endpoint has a Core binary or relay config.
func Open(ctx context.Context, role string, signal Signal, secret []byte, sessionID string) (net.Conn, func(), error) {
	opts, err := configuredOptions()
	if err != nil {
		opts = options{unavailable: strings.TrimPrefix(err.Error(), ErrUnavailable.Error()+": ")}
	}
	return open(ctx, role, signal, secret, sessionID, opts)
}

func open(ctx context.Context, role string, signal Signal, secret []byte, sessionID string, opts options) (_ net.Conn, cleanup func(), err error) {
	if role != "customer" && role != "merchant" || signal == nil || len(secret) < 32 || sessionID == "" {
		return nil, nil, errors.New("invalid EasyTier probe session")
	}
	ctx, stop := context.WithTimeout(ctx, 2*time.Hour)
	setup, cancelSetup := context.WithTimeout(ctx, 30*time.Second)
	defer cancelSetup()
	unavailable := opts.unavailable
	abs, absErr := filepath.Abs(opts.core)
	if info, e := os.Stat(abs); unavailable == "" && (absErr != nil || e != nil || info.IsDir() || opts.core == "") {
		unavailable = "Core 未安装或路径不可用"
	}
	if unavailable == "" && !opts.local && len(opts.peers) == 0 {
		unavailable = "未配置发现及中继节点"
	}
	if e := signal.Send(setup, "easytier-capability", capability{Available: unavailable == ""}); e != nil {
		stop()
		return nil, nil, e
	}
	var peer capability
	if e := signal.Receive(setup, "easytier-capability", &peer); e != nil {
		stop()
		return nil, nil, e
	}
	if unavailable != "" || !peer.Available {
		stop()
		if unavailable == "" {
			unavailable = "对端缺少 Core 或发现及中继节点配置"
		}
		return nil, nil, fmt.Errorf("%w: %s", ErrUnavailable, unavailable)
	}
	var listener net.Listener
	var conn net.Conn
	var process managedProcess
	var work string
	var once sync.Once
	cleanup = func() {
		once.Do(func() {
			stop()
			if listener != nil {
				listener.Close()
			}
			if conn != nil {
				conn.Close()
			}
			if process != nil {
				process.Close()
			}
			if work != "" {
				os.RemoveAll(work)
			}
		})
	}
	success := false
	defer func() {
		if !success {
			cleanup()
		}
	}()
	var d descriptor
	localListener := ""
	if role == "customer" {
		listener, err = net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, cleanup, errors.New("EasyTier 本地探测入口不可用")
		}
		d.Port = listener.Addr().(*net.TCPAddr).Port
		d.Network, err = randomHex(16)
		if err != nil {
			return nil, cleanup, err
		}
		d.Key, err = randomHex(32)
		if err != nil {
			return nil, cleanup, err
		}
		if opts.local {
			port, e := reservePort()
			if e != nil {
				return nil, cleanup, e
			}
			localListener = "tcp://127.0.0.1:" + strconv.Itoa(port)
			d.LocalPeer = localListener
		}
		if err = signal.Send(setup, "easytier-network", d); err != nil {
			return nil, cleanup, err
		}
	} else {
		if err = signal.Receive(setup, "easytier-network", &d); err != nil {
			return nil, cleanup, err
		}
	}
	if err = d.validate(); err != nil {
		return nil, cleanup, err
	}
	peers := append([]string(nil), opts.peers...)
	if opts.local && role == "merchant" {
		u, e := url.Parse(d.LocalPeer)
		if e != nil || u.Scheme != "tcp" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
			return nil, cleanup, errors.New("invalid local EasyTier fixture")
		}
		peers = []string{d.LocalPeer}
	}
	forward := 0
	if role == "merchant" {
		forward, err = reservePort()
		if err != nil {
			return nil, cleanup, err
		}
	}
	work, err = os.MkdirTemp("", "pairshell-easytier-live-")
	if err != nil {
		return nil, cleanup, errors.New("EasyTier 临时目录不可用")
	}
	if err = securefile.Mkdir(work); err != nil {
		return nil, cleanup, errors.New("EasyTier 无法保护临时配置目录")
	}
	config := filepath.Join(work, "probe.toml")
	configuration := renderConfig(role, d, peers, forward, localListener)
	if opts.relayOnly {
		configuration = "stun_servers = []\nstun_servers_v6 = []\n" + configuration
		configuration = strings.Replace(configuration, "[flags]", "[flags]\ndisable_p2p = true\ndisable_tcp_hole_punching = true\ndisable_udp_hole_punching = true", 1)
	}
	if err = securefile.Write(config, []byte(configuration)); err != nil {
		return nil, cleanup, errors.New("EasyTier 无法安全写入临时配置")
	}
	process, err = startCore(abs, config, work)
	localStarted := started{OK: err == nil}
	if e := signal.Send(setup, "easytier-started", localStarted); e != nil {
		return nil, cleanup, e
	}
	var remoteStarted started
	if e := signal.Receive(setup, "easytier-started", &remoteStarted); e != nil {
		return nil, cleanup, e
	}
	if !localStarted.OK || !remoteStarted.OK {
		return nil, cleanup, errors.New("EasyTier Core 启动失败")
	}
	// Closing only the setup context must not close an established test channel.
	acceptDone := make(chan struct{})
	go func() {
		select {
		case <-process.Done():
			if listener != nil {
				listener.Close()
			}
		case <-ctx.Done():
			if listener != nil {
				listener.Close()
			}
		case <-setup.Done():
			select {
			case <-acceptDone:
			default:
				if listener != nil {
					listener.Close()
				}
			}
		case <-acceptDone:
		}
	}()
	if role == "customer" {
		for {
			conn, err = listener.Accept()
			if err != nil {
				return nil, cleanup, errors.New("EasyTier 等待探测通道超时或取消")
			}
			accepted := conn
			stopHandshakeClose := context.AfterFunc(setup, func() { accepted.Close() })
			deadline, _ := setup.Deadline()
			if attempt := time.Now().Add(2 * time.Second); attempt.Before(deadline) {
				deadline = attempt
			}
			conn.SetDeadline(deadline)
			want := handshakeToken(secret, sessionID, d.Network, "merchant")
			got := make([]byte, len(want))
			if _, err = io.ReadFull(conn, got); err == nil && hmac.Equal(got, want) {
				if _, err = conn.Write(handshakeToken(secret, sessionID, d.Network, "customer")); err == nil {
					if _, err = io.ReadFull(conn, got); err == nil && hmac.Equal(got, handshakeToken(secret, sessionID, d.Network, "merchant-confirm")) {
						stopHandshakeClose()
						break
					}
				}
			}
			stopHandshakeClose()
			conn.Close()
			conn = nil
			if setup.Err() != nil {
				return nil, cleanup, setup.Err()
			}
		}
		listener.Close()
		close(acceptDone)
	} else {
		close(acceptDone)
		for {
			conn, err = (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext(setup, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(forward)))
			if err == nil {
				attemptConn := conn
				stopAttempt := context.AfterFunc(setup, func() { attemptConn.Close() })
				deadline, _ := setup.Deadline()
				if attempt := time.Now().Add(time.Second); attempt.Before(deadline) {
					deadline = attempt
				}
				conn.SetDeadline(deadline)
				want := handshakeToken(secret, sessionID, d.Network, "merchant")
				if _, err = conn.Write(want); err == nil {
					got := make([]byte, len(want))
					if _, err = io.ReadFull(conn, got); err == nil && hmac.Equal(got, handshakeToken(secret, sessionID, d.Network, "customer")) {
						if _, err = conn.Write(handshakeToken(secret, sessionID, d.Network, "merchant-confirm")); err == nil {
							stopAttempt()
							break
						}
					}
				}
				stopAttempt()
				conn.Close()
				conn = nil
			}
			select {
			case <-setup.Done():
				return nil, cleanup, setup.Err()
			case <-process.Done():
				return nil, cleanup, errors.New("EasyTier Core 意外退出")
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	conn.SetDeadline(time.Time{})
	go func() {
		select {
		case <-ctx.Done():
		case <-process.Done():
		}
		cleanup()
	}()
	success = true
	return conn, cleanup, nil
}

func reservePort() (int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
func quote(value string) string { b, _ := json.Marshal(value); return string(b) }
func renderConfig(role string, d descriptor, peers []string, forward int, localListener string) string {
	ip := "10.199.0.1"
	if role == "merchant" {
		ip = "10.199.0.2"
	}
	listeners := []string{"tcp://0.0.0.0:0", "udp://0.0.0.0:0"}
	if localListener != "" {
		listeners = []string{localListener}
	}
	var s strings.Builder
	fmt.Fprintf(&s, "instance_name = \"pairshell-probe\"\nipv4 = %s\ntcp_whitelist = [\"%d\"]\nudp_whitelist = [\"0\"]\nlisteners = [", quote(ip), d.Port)
	for i, l := range listeners {
		if i > 0 {
			s.WriteString(",")
		}
		s.WriteString(quote(l))
	}
	s.WriteString("]\n")
	if localListener != "" || d.LocalPeer != "" {
		s.WriteString("stun_servers = []\nstun_servers_v6 = []\n")
	}
	fmt.Fprintf(&s, "[network_identity]\nnetwork_name = %s\nnetwork_secret = %s\n", quote("ps-"+d.Network), quote(d.Key))
	for _, peer := range peers {
		fmt.Fprintf(&s, "[[peer]]\nuri = %s\n", quote(peer))
	}
	if role == "merchant" {
		fmt.Fprintf(&s, "[[port_forward]]\nproto = \"tcp\"\nbind_addr = \"127.0.0.1:%d\"\ndst_addr = \"10.199.0.1:%d\"\n", forward, d.Port)
	}
	s.WriteString("[flags]\nno_tun = true\nuse_smoltcp = true\nbind_device = false\nenable_ipv6 = false\naccept_dns = false\ndisable_upnp = true\nenable_exit_node = false\nenable_udp_broadcast_relay = false\nrelay_network_whitelist = \"\"\ndisable_relay_data = true\n[console_logger]\nlevel = \"error\"\n")
	return s.String()
}

type managedProcess interface {
	Close() error
	Done() <-chan struct{}
}

func cleanEnvironment() []string {
	var result []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "ET_") {
			result = append(result, entry)
		}
	}
	return result
}
