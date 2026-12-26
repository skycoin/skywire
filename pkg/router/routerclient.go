// Package router pkg/router/routerclient.go c2-net-routing
package router

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// Client is used to interact with the router's API remotely. The setup node uses this.
type Client struct {
	rpc  *rpc.Client
	conn io.ReadWriteCloser // raw DMSG stream, kept for deadline management
	rPK  cipher.PubKey      // public key of remote router
	log  logging.FieldLogger
}

// DialTimeout caps one dial, or unreachable visors leak goroutines. Keep it short to free
// ephemeral ports.
const DialTimeout = 10 * time.Second

// DialError names the PK that failed to dial, so a flaky source does not trip the
// destination's circuit breaker.
type DialError struct {
	PK  cipher.PubKey
	Err error
}

// Error keeps the legacy "dial <pk>@<port>: <inner>" format for log greps.
func (e *DialError) Error() string {
	return fmt.Sprintf("dial %v@%v: %v", e.PK, skyenv.DmsgAwaitSetupPort, e.Err)
}

// Unwrap exposes the inner error for errors.Is / errors.As.
func (e *DialError) Unwrap() error { return e.Err }

// DialFailedPK returns the undialable PK. setupmetrics probes for it by anonymous interface
// to avoid an import cycle.
func (e *DialError) DialFailedPK() cipher.PubKey { return e.PK }

// errNoClientAvailable is the inner ReserveError when the id reserver got no client for a
// hop.
var errNoClientAvailable = errors.New("no client available")

// ReserveError names the hop whose route-ID reservation failed, so the destination is not
// blamed. The message format must not change.
type ReserveError struct {
	PK  cipher.PubKey
	Err error
}

// Error preserves the legacy "reserve routeID from <pk> failed: <inner>"
// wording.
func (e *ReserveError) Error() string {
	return fmt.Sprintf("reserve routeID from %s failed: %v", e.PK, e.Err)
}

// Unwrap exposes the inner error for errors.Is / errors.As.
func (e *ReserveError) Unwrap() error { return e.Err }

// DialFailedPK reports the remote whose reservation failed, through the
// same anonymous interface setupmetrics probes for on DialError.
func (e *ReserveError) DialFailedPK() cipher.PubKey { return e.PK }

// NewClient creates a new Client.
func NewClient(ctx context.Context, dialer network.Dialer, rPK cipher.PubKey) (*Client, error) {
	dialCtx, dialCancel := context.WithTimeout(ctx, DialTimeout)
	defer dialCancel()

	s, err := dialer.Dial(dialCtx, rPK, skyenv.DmsgAwaitSetupPort)
	if err != nil {
		return nil, &DialError{PK: rPK, Err: err}
	}

	return NewClientFromRaw(s, rPK), nil
}

// NewClientFromRaw creates a new client from a raw connection.
func NewClientFromRaw(conn io.ReadWriteCloser, rPK cipher.PubKey) *Client {
	return &Client{
		rpc:  rpc.NewClient(conn),
		conn: conn,
		rPK:  rPK,
		log:  logging.MustGetLogger(fmt.Sprintf("router_client:%s", rPK.String())),
	}
}

// Close closes a Client. Safe to call multiple times.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	err := c.rpc.Close()
	// Ignore "connection is shut down" — the RPC client was already closed
	// (e.g., by context cancellation in call()).
	if err != nil && err.Error() == "connection is shut down" {
		return nil
	}
	return err
}

// AddEdgeRules adds forward and consume rules to router (forward and reverse).
func (c *Client) AddEdgeRules(ctx context.Context, rules routing.EdgeRules) (ok bool, err error) {
	const method = "AddEdgeRules"
	err = c.call(ctx, method, rules, &ok)
	return ok, err
}

// AddIntermediaryRules adds intermediary rules to router.
func (c *Client) AddIntermediaryRules(ctx context.Context, rules []routing.Rule) (ok bool, err error) {
	const method = "AddIntermediaryRules"
	err = c.call(ctx, method, rules, &ok)
	return ok, err
}

// DelRules removes remote rules, used to clean up after a partial failure instead of
// waiting for keepalive GC.
func (c *Client) DelRules(ctx context.Context, routeIDs []routing.RouteID) (ok bool, err error) {
	const method = "DelRules"
	err = c.call(ctx, method, routeIDs, &ok)
	return ok, err
}

// ReserveIDs reserves n IDs and returns them.
func (c *Client) ReserveIDs(ctx context.Context, n uint8) (rtIDs []routing.RouteID, err error) {
	const method = "ReserveIDs"
	err = c.call(ctx, method, n, &rtIDs)
	return rtIDs, err
}

// rpcDeadline bounds each call and is reset per call, so pooled conns survive idle.
const rpcDeadline = 30 * time.Second

// streamIdleTimeoutForPool is the pooled read deadline, matching dmsg.StreamIdleTimeout, or
// ephemeral ports are never freed.
const streamIdleTimeoutForPool = 2 * time.Minute

func (c *Client) call(ctx context.Context, method string, args any, reply any) error {
	if c == nil || c.rpc == nil {
		return errors.New("router client not initialized")
	}

	// Set a fresh deadline for this RPC call on both read and write.
	deadline := time.Now().Add(rpcDeadline)
	if conn, ok := c.conn.(interface{ SetDeadline(time.Time) error }); ok {
		conn.SetDeadline(deadline) //nolint:errcheck,gosec
	}

	call := c.rpc.Go(RPCName+"."+method, args, reply, nil)
	select {
	case <-ctx.Done():
		// Close the RPC client, or the abandoned call keeps the stream and ~40MB of buffers alive.
		c.rpc.Close() //nolint:errcheck,gosec
		return ctx.Err()
	case <-call.Done:
		// Clear the write deadline but restore the read one, or the input goroutine blocks forever
		// and the port leaks.
		if c.conn != nil {
			if conn, ok := c.conn.(interface {
				SetReadDeadline(time.Time) error
				SetWriteDeadline(time.Time) error
			}); ok {
				conn.SetWriteDeadline(time.Time{})                             //nolint:errcheck,gosec
				conn.SetReadDeadline(time.Now().Add(streamIdleTimeoutForPool)) //nolint:errcheck,gosec
			}
		}
		return call.Error
	}
}
