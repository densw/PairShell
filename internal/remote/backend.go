package remote

import (
	"context"
	"errors"
	"net"
	"pairshell/internal/transport"
)

type routeReporter interface{ RouteStatus() transport.RouteStatus }
type routeSource struct{ reporter routeReporter }

// openTransport is called only after identity verification and explicit consent.
func (c *coordinator) openTransport(ctx context.Context, stop context.CancelFunc) (conn net.Conn, cleanup func(), err error) {
	c.startNetworkEventRecorder(ctx)
	c.startNetworkDiagnostics(ctx)
	defer func() {
		if err == nil && conn != nil {
			c.startDiagnosticExchange(ctx)
		}
	}()
	if c.useTailcat {
		c.recordConnection("transport.tailcat.start", "tailcat", "tailcat setup started", nil)
		conn, cleanup, err := c.tailcatStream(ctx)
		if err == nil {
			c.recordConnection("transport.tailcat.connected", "tailcat", "tailcat setup completed", nil)
		} else {
			c.recordConnection("transport.tailcat.failure", "tailcat", "tailcat setup failed", err)
		}
		if !errors.Is(err, errTailcatUnavailable) || c.transportMode == "tailcat" {
			if err != nil {
				c.recordConnection("failure", "tailcat", "tailcat connection failed", err)
			}
			return conn, cleanup, err
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		c.route.Store(nil)
		c.recordConnection("fallback.start", "webrtc", "tailcat unavailable; WebRTC fallback started", nil)
	}
	c.recordConnection("transport.webrtc.start", "webrtc", "WebRTC setup started", nil)
	conn, peers, err := c.candidatePaths(ctx, stop)
	if err != nil {
		c.recordConnection("failure", "webrtc", "WebRTC connection failed", err)
	} else {
		c.recordConnection("transport.webrtc.connected", "webrtc", "WebRTC setup completed", nil)
	}
	return conn, func() { closeCandidates(peers) }, err
}

func closeStream(conn net.Conn) error {
	if c, ok := conn.(*transport.Conn); ok {
		return c.GracefulClose()
	}
	return conn.Close()
}
