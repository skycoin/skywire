// Package visor pkg/visor/dmsg_rpc_transport_oracle.go c3-vis-core
// Gets a peer's own transports over visor RPC for RSN-oracle 2-hop routes, since TPD's view
// of a busy exit is under-filled.
package visor

import (
	"context"
	"errors"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// dmsgRPCTransportOracle reads dst's transports over visor RPC, whitelisted to its
// hypervisors and pty peers, so never use it as the sole source.
type dmsgRPCTransportOracle struct {
	dmsgC *dmsg.Client
	log   *logging.Logger
}

// newDmsgRPCTransportOracle returns a true nil interface without a dmsg client, so nil
// checks work.
func newDmsgRPCTransportOracle(dmsgC *dmsg.Client, log *logging.Logger) router.DstTransportOracle {
	if dmsgC == nil {
		return nil
	}
	return &dmsgRPCTransportOracle{dmsgC: dmsgC, log: log}
}

func (o *dmsgRPCTransportOracle) DstTransports(ctx context.Context, _, dst cipher.PubKey) ([]*transport.Entry, error) {
	conn, err := o.dmsgC.DialStream(ctx, dmsg.Addr{PK: dst, Port: skyenv.DmsgVisorRPCPort})
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }() //nolint:errcheck
	// Bound the RPC round-trip to the oracle's deadline (net/rpc ignores ctx).
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl) //nolint:errcheck
	}

	api := visorapi.NewRPCClient(o.log, conn, visorapi.RPCPrefix, 0)
	sums, err := api.Transports(nil, nil, false)
	if err != nil {
		return nil, err
	}

	out := make([]*transport.Entry, 0, len(sums))
	for _, s := range sums {
		if s == nil {
			continue
		}
		// s.Local is dst. MakeEntry sorts edges, so RemoteEdge(dst) yields the intermediate.
		e := transport.MakeEntry(dst, s.Remote, s.Type, s.Label)
		out = append(out, &e)
	}
	if len(out) == 0 {
		return nil, errors.New("dmsg-rpc oracle: destination reported no transports")
	}
	return out, nil
}

// compositeDstOracle returns the first non-empty result, the RSN-signed oracle before the
// visor RPC one, skipping nil members.
type compositeDstOracle struct {
	oracles []router.DstTransportOracle
}

func newCompositeDstOracle(oracles ...router.DstTransportOracle) router.DstTransportOracle {
	live := make([]router.DstTransportOracle, 0, len(oracles))
	for _, o := range oracles {
		if o != nil {
			live = append(live, o)
		}
	}
	if len(live) == 0 {
		return nil
	}
	if len(live) == 1 {
		return live[0]
	}
	return &compositeDstOracle{oracles: live}
}

// perSourceTimeout bounds each source, so a slow first one cannot use the whole deadline.
const perSourceTimeout = 6 * time.Second

func (c *compositeDstOracle) DstTransports(ctx context.Context, src, dst cipher.PubKey) ([]*transport.Entry, error) {
	var lastErr error
	for _, o := range c.oracles {
		mctx, cancel := context.WithTimeout(ctx, perSourceTimeout)
		entries, err := o.DstTransports(mctx, src, dst)
		cancel()
		if err == nil && len(entries) > 0 {
			return entries, nil
		}
		if err != nil {
			lastErr = err
		}
		if ctx.Err() != nil { // overall budget exhausted
			break
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("composite oracle: no transports from any source")
}
