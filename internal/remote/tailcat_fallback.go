package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	"pairshell/internal/pairing"
)

var errTailcatUnavailable = errors.New("tailcat setup unavailable")

// v2 adds an authenticated result barrier before either endpoint starts SSH.
// A local connection alone is insufficient: the peer must also have succeeded.
type tailcatResult struct {
	Outcome string `json:"outcome"` // ready, fallback, or abort
}

type tailcatAttempt struct {
	c          *coordinator
	peerResult *tailcatResult
	descriptor bool
}

func setupSignalError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errTailcatUnavailable
	}
	return err
}

func (a *tailcatAttempt) result(signal pairing.Signal) error {
	var result tailcatResult
	if err := json.Unmarshal(signal.Payload, &result); err != nil {
		return err
	}
	if result.Outcome != "ready" && result.Outcome != "fallback" && result.Outcome != "abort" {
		return errors.New("invalid tailcat result")
	}
	a.peerResult = &result
	return nil
}

func (a *tailcatAttempt) decodeDescriptor(signal pairing.Signal, kind string, out any) error {
	if signal.Type != kind || a.descriptor {
		return errors.New("unexpected tailcat signal")
	}
	a.descriptor = true
	var encrypted []byte
	if err := json.Unmarshal(signal.Payload, &encrypted); err != nil {
		return err
	}
	return a.c.openTailcat(encrypted, out)
}

func (a *tailcatAttempt) receiveTailcat(ctx context.Context, kind string, out any) error {
	signal, err := a.c.receiveSignal(ctx)
	if err != nil {
		return err
	}
	if signal.Type == "tailcat-result" {
		if err := a.result(signal); err != nil {
			return err
		}
		if a.peerResult.Outcome == "fallback" {
			return errTailcatUnavailable
		}
		return errors.New("peer aborted tailcat setup or sent premature readiness")
	}
	return a.decodeDescriptor(signal, kind, out)
}

func (c *coordinator) tailcatStream(ctx context.Context) (net.Conn, func(), error) {
	// Cover a peer still blocked in its 30-second setup even if we fail early.
	deadline := time.Now().Add(40 * time.Second)
	a := &tailcatAttempt{c: c}
	conn, cleanup, setupErr := a.connect(ctx)
	return a.finish(ctx, deadline, conn, cleanup, setupErr)
}

func (a *tailcatAttempt) finish(ctx context.Context, deadline time.Time, conn net.Conn, cleanup func(), setupErr error) (net.Conn, func(), error) {
	c := a.c
	keep := false
	defer func() {
		if !keep && cleanup != nil {
			cleanup()
		}
	}()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	result := tailcatResult{Outcome: "ready"}
	if setupErr != nil {
		result.Outcome = "abort"
		if errors.Is(setupErr, errTailcatUnavailable) {
			result.Outcome = "fallback"
		}
	}
	syncCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := c.send(syncCtx, "tailcat-result", result); err != nil {
		return nil, nil, err
	}
	if result.Outcome == "abort" {
		return nil, nil, setupErr
	}
	for a.peerResult == nil {
		signal, err := c.receiveSignal(syncCtx)
		if err != nil {
			return nil, nil, err
		}
		if signal.Type == "tailcat-result" {
			if err := a.result(signal); err != nil {
				return nil, nil, err
			}
			continue
		}
		// A descriptor sent before a setup timeout may still be queued. Drain
		// exactly the one permitted by this role, authenticating and decrypting
		// it before allowing the following result to complete the barrier.
		if c.role == "merchant" {
			var offer tailcatOffer
			if err := a.decodeDescriptor(signal, "tailcat-offer", &offer); err != nil {
				return nil, nil, err
			}
			if err := offer.validate(); err != nil {
				return nil, nil, err
			}
		} else {
			var client tailcatClient
			if err := a.decodeDescriptor(signal, "tailcat-client", &client); err != nil {
				return nil, nil, err
			}
			if client.Key.IsZero() {
				return nil, nil, errors.New("invalid tailcat client")
			}
		}
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if a.peerResult.Outcome == "abort" {
		return nil, nil, errors.New("peer aborted tailcat setup")
	}
	if result.Outcome == "fallback" || a.peerResult.Outcome == "fallback" {
		return nil, nil, errTailcatUnavailable
	}
	keep = true
	return conn, cleanup, nil
}
