package remote

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/netcheck"
	"tailscale.com/net/netmon"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/opt"
)

func (c *coordinator) hasNetworkObserver() bool {
	return c.diagnostics != nil && c.diagnostics.record != nil
}

// The probe uses its own sockets. It does not change firewall/router settings,
// and is evidence about this host's reachability, not the active tunnel socket.
func (c *coordinator) startNetworkDiagnostics(ctx context.Context) {
	if !c.hasNetworkObserver() || ctx.Err() != nil {
		return
	}
	c.recordNetworkEvent("network.netcheck.start", "UDP and NAT observation started", map[string]any{"independent_socket": true, "budget_ms": 8000})
	go func() {
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		options := []any{}
		if c.role == "customer" {
			options = append(options, tailcat.ExpandForServer)
		}
		if mapURL := os.Getenv("PAIRSHELL_DERP_MAP_URL"); mapURL != "" {
			options = append(options, tailcat.DERPMapURL(mapURL))
		}
		dm, err := tailcat.FetchDERPMap(probe, options...)
		if err != nil {
			c.netcheckFailure(probe, "derp_map_unavailable")
			return
		}
		nc := &netcheck.Client{NetMon: netmon.NewStatic(), Logf: func(string, ...any) {}}
		if err := standaloneNetworkCheck(probe, nc); err != nil {
			c.netcheckFailure(probe, "udp_socket_unavailable")
			return
		}
		report, err := nc.GetReport(probe, dm, &netcheck.GetReportOpts{OnlySTUN: true})
		if err != nil {
			c.netcheckFailure(probe, "netcheck_failed")
			return
		}
		if probe.Err() != nil {
			c.netcheckFailure(probe, "netcheck_failed")
			return
		}
		c.recordNetworkEvent("network.netcheck.result", "UDP and NAT observation completed", netcheckDetails(report))
	}()
}

// Use independent standard sockets instead of netcheck.Standalone's netns
// wrapper. That wrapper is configured globally by tailcat later in startup;
// depending on its current setting would make this observation race startup.
func standaloneNetworkCheck(ctx context.Context, client *netcheck.Client) error {
	var sockets [2]*net.UDPConn
	for i, network := range []string{"udp4", "udp6"} {
		socket, err := net.ListenUDP(network, &net.UDPAddr{})
		if err != nil {
			continue
		}
		sockets[i] = socket
		go func() { <-ctx.Done(); socket.Close() }()
		go func() {
			buffer := make([]byte, 64<<10)
			for {
				n, source, err := socket.ReadFromUDPAddrPort(buffer)
				if err != nil {
					return
				}
				client.ReceiveSTUNPacket(buffer[:n], source)
			}
		}()
	}
	if sockets[0] == nil && sockets[1] == nil {
		return errors.New("no UDP observation socket")
	}
	client.SendPacket = func(packet []byte, address netip.AddrPort) (int, error) {
		socket := sockets[0]
		if address.Addr().Is6() {
			socket = sockets[1]
		}
		if socket == nil {
			return 0, errors.New("UDP address family unavailable")
		}
		return socket.WriteToUDPAddrPort(packet, address)
	}
	return nil
}

func (c *coordinator) netcheckFailure(ctx context.Context, code string) {
	if ctx.Err() == context.Canceled {
		code = "cancelled"
	} else if ctx.Err() == context.DeadlineExceeded {
		code = "timeout"
	}
	c.recordNetworkEvent("network.netcheck.failure", "UDP and NAT observation did not complete", map[string]any{"error_code": code, "independent_socket": true})
}

func optionalNetworkBool(value opt.Bool) any {
	if boolean, known := value.Get(); known {
		return boolean
	}
	return nil
}

func netcheckDetails(report *netcheck.Report) map[string]any {
	details := map[string]any{
		"independent_socket": true, "probe_protocol": "stun_udp", "udp": report.UDP,
		"ipv4": report.IPv4, "ipv6": report.IPv6, "ipv4_can_send": report.IPv4CanSend, "ipv6_can_send": report.IPv6CanSend,
		"mapping_varies_by_dest_ip": optionalNetworkBool(report.MappingVariesByDestIP),
		"upnp":                      optionalNetworkBool(report.UPnP), "pmp": optionalNetworkBool(report.PMP), "pcp": optionalNetworkBool(report.PCP),
		"preferred_derp": int(report.PreferredDERP), "global_v4": nil, "global_v6": nil,
	}
	if report.GlobalV4.IsValid() {
		details["global_v4"] = report.GlobalV4.String()
	}
	if report.GlobalV6.IsValid() {
		details["global_v6"] = report.GlobalV6.String()
	}
	ids := make([]int, 0, len(report.RegionLatency))
	for id := range report.RegionLatency {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	latencies := make([]map[string]any, 0, min(len(ids), 8))
	for _, id := range ids[:min(len(ids), 8)] {
		latencies = append(latencies, map[string]any{"derp_region_id": id, "rtt_ms": report.RegionLatency[tailcfg.DERPRegionID(id)].Milliseconds()})
	}
	details["region_latencies"] = latencies
	return details
}

// Only recognized format strings and specifically typed safe arguments are
// translated. In particular, ArgWriter/Stringer functions and arbitrary errors
// are never rendered: NetworkMap and address descriptors can contain secrets.
func (c *coordinator) networkLogger() func(string, ...any) {
	if !c.hasNetworkObserver() {
		return func(string, ...any) {}
	}
	c.recordNetworkEvent("network.observation.coverage", "Network observation enabled; unreported discovery steps remain unknown", map[string]any{
		"upstream_log_allowlist": true, "verbose_discovery_logs": "enabled_per_session", "unobserved_means": "unknown", "max_log_events": 64,
	})
	var mu sync.Mutex
	counts := map[string]int{}
	total := 0
	return func(format string, args ...any) {
		stage, details := translateNetworkLog(format, args)
		if stage == "" {
			return
		}
		mu.Lock()
		if total >= 64 || counts[stage] >= 8 {
			mu.Unlock()
			return
		}
		total++
		counts[stage]++
		details["category_observations"] = counts[stage]
		mu.Unlock()
		c.recordNetworkEvent(stage, "Observed network transport activity", details)
	}
}

func networkInteger(args []any, index int) any {
	if index < 0 || index >= len(args) {
		return nil
	}
	switch value := args[index].(type) {
	case int:
		return value
	case int64:
		return value
	case uint16:
		return int(value)
	case tailcfg.DERPRegionID:
		return int(value)
	}
	return nil
}

func networkLogPath(arg any) string {
	text, ok := arg.(string)
	if !ok {
		return "unknown"
	}
	if strings.HasPrefix(text, "derp-") {
		return "relay"
	}
	if _, err := netip.ParseAddrPort(text); err == nil {
		return "udp"
	}
	return "unknown"
}

func translateNetworkLog(format string, args []any) (string, map[string]any) {
	details := map[string]any{"path_evidence": "upstream_log", "observed": true}
	switch {
	case strings.HasSuffix(format, "tailcat: endpoint advertisement sent: count=%d"):
		details["direction"], details["endpoint_count"], details["send_accepted"] = "sent", networkInteger(args, 0), true
		return "network.discovery.call_me_maybe", details
	case strings.HasSuffix(format, "tailcat: endpoint advertisement failed: count=%d"):
		details["direction"], details["endpoint_count"], details["send_accepted"] = "failed", networkInteger(args, 0), false
		details["error_code"] = "endpoint_advertisement_failed"
		return "network.discovery.error", details
	case strings.HasSuffix(format, "magicsock: endpoints changed: %s"):
		details["endpoint_count"] = nil // deferred ArgWriter is deliberately not evaluated
		return "network.discovery.endpoints", details
	case strings.HasSuffix(format, "magicsock: disco: %v<-%v (%v, %v)  got call-me-maybe, %d endpoints"):
		details["direction"], details["endpoint_count"] = "received", networkInteger(args, 4)
		return "network.discovery.call_me_maybe", details
	case strings.HasSuffix(format, "magicsock: STUN done; sending call-me-maybe to %v %v"):
		details["direction"] = "sending"
		return "network.discovery.call_me_maybe", details
	case strings.HasSuffix(format, "magicsock: disco: %v->%v (%v, %v) sent %v len %v\n") && len(args) >= 5:
		summary, _ := args[4].(string)
		details["probe_path"] = networkLogPath(args[3])
		if summary == "call-me-maybe" {
			details["direction"] = "sent"
			return "network.discovery.call_me_maybe", details
		}
		if strings.HasPrefix(summary, "ping tx=") {
			if details["probe_path"] == "relay" {
				return "network.discovery.relay_ping", details
			}
			if details["probe_path"] == "udp" {
				return "network.discovery.udp_ping", details
			}
			return "network.discovery.ping", details
		}
	case strings.HasSuffix(format, "magicsock: disco: timeout waiting for pong %x from %v (%v, %v)"):
		return "network.discovery.probe_timeout", details
	case strings.HasSuffix(format, "magicsock: disco: %v<-%v (%v, %v)  got pong tx=%x latency=%v pktlen=%v pong.src=%v%v"):
		if len(args) > 5 {
			if latency, ok := args[5].(time.Duration); ok {
				details["rtt_ms"] = latency.Milliseconds()
			}
		}
		// Upstream supplies its private epAddr type here. Do not render an
		// arbitrary Stringer or assume that the response arrived over UDP.
		details["response_transport"] = "unknown"
		return "network.discovery.pong", details
	case strings.HasSuffix(format, "magicsock: derp-%d connected; connGen=%v"):
		details["derp_region_id"] = networkInteger(args, 0)
		return "network.relay.connected", details
	case strings.HasSuffix(format, "magicsock: disco: node %v %v now using %v mtu=%v tx=%x"), strings.HasSuffix(format, "magicsock: disco: node %v %v now using %v mtu=%v"):
		return "network.path.selection", details
	case strings.HasSuffix(format, "magicsock: netInfo update: %+v") && len(args) > 0:
		if info, ok := args[0].(*tailcfg.NetInfo); ok && info != nil {
			details["udp"] = optionalNetworkBool(info.WorkingUDP)
			details["ipv6"] = optionalNetworkBool(info.WorkingIPv6)
			details["mapping_varies_by_dest_ip"] = optionalNetworkBool(info.MappingVariesByDestIP)
			return "network.netinfo", details
		}
	case strings.HasSuffix(format, "magicsock: endpoint update (%s) failed: %v"), strings.HasSuffix(format, "advertiseEndpoints to %v: %v"):
		details["error_code"] = "endpoint_discovery_failed"
		return "network.discovery.error", details
	}
	return "", nil
}

func probeNetworkDetails(result *ipnstate.PingResult, err error) map[string]any {
	details := map[string]any{"path_evidence": "probe_response", "probe_first_response": true, "actual_path_confirmed": false, "probe_path": "unknown"}
	if err != nil {
		details["error_code"] = "probe_failed"
		if err == context.DeadlineExceeded {
			details["error_code"] = "timeout"
		}
		return details
	}
	if result == nil {
		return details
	}
	details["rtt_ms"] = result.LatencySeconds * 1000
	details["derp_region_id"] = int(result.DERPRegionID)
	details["derp_region_code"] = result.DERPRegionCode
	if endpoint, parseErr := netip.ParseAddrPort(result.Endpoint); parseErr == nil {
		details["direct_endpoint"] = endpoint.String()
		details["probe_path"] = "direct"
	} else if result.DERPRegionID != 0 {
		details["probe_path"] = "relay"
	}
	return details
}

func (c *coordinator) networkProbeRecorder(ctx context.Context) func(map[string]any) {
	if !c.hasNetworkObserver() {
		return nil
	}
	lastPath, lastError := "", ""
	lastAt := time.Time{}
	total := 0
	return func(details map[string]any) {
		if ctx.Err() != nil || total >= 64 {
			return
		}
		path, _ := details["probe_path"].(string)
		code, _ := details["error_code"].(string)
		if path == lastPath && code == lastError && time.Since(lastAt) < 30*time.Second {
			return
		}
		lastPath, lastError, lastAt = path, code, time.Now()
		total++
		c.recordNetworkEvent("network.probe", "Disco probe response observed; this is not independent proof of the data path", details)
	}
}

func serverNetworkDetails(status *ipnstate.Status, pinned key.NodePublic) map[string]any {
	details := map[string]any{"path_evidence": "server_status", "selected": "unknown", "cur_addr": nil, "relay": nil}
	if status == nil || status.Peer[pinned] == nil {
		return details
	}
	peer := status.Peer[pinned]
	details["rx_bytes"], details["tx_bytes"] = peer.RxBytes, peer.TxBytes
	details["last_handshake"] = peer.LastHandshake
	if endpoint, err := netip.ParseAddrPort(peer.CurAddr); err == nil {
		details["cur_addr"], details["selected"] = endpoint.String(), "direct"
	} else if peer.Relay != "" {
		details["selected"] = "relay"
	}
	details["relay"] = peer.Relay
	return details
}

func (c *coordinator) monitorTailcatServer(ctx context.Context, server *tailcat.Server, pinned key.NodePublic) {
	if !c.hasNetworkObserver() {
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	lastPath, lastAddr := "", ""
	lastAt := time.Time{}
	total := 0
	for ctx.Err() == nil && total < 64 {
		details := serverNetworkDetails(server.Status(), pinned)
		path, _ := details["selected"].(string)
		addr, _ := details["cur_addr"].(string)
		if path != lastPath || addr != lastAddr || time.Since(lastAt) >= 30*time.Second {
			lastPath, lastAddr, lastAt = path, addr, time.Now()
			total++
			c.recordNetworkEvent("network.path.status", "Pinned customer's actual local sending path observed", details)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
