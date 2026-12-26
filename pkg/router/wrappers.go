// Package router pkg/router/wrappers.go c2-net-routing
package router

import (
	"context"
	"errors"
	"fmt"
	"io"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// EmbeddedSetupNode is an interface for embedded route setup-nodes that can
// create route groups locally without dialing a remote setup-node.
type EmbeddedSetupNode interface {
	// CreateRouteGroup creates a route group using the embedded setup-node's dmsg client.
	CreateRouteGroup(ctx context.Context, biRt routing.BidirectionalRoute) (routing.EdgeRules, error)
	// PK returns the public key of the embedded setup-node.
	PK() cipher.PubKey
	// DmsgClient returns the dmsg client used by the embedded setup-node.
	DmsgClient() *dmsg.Client
}

type setupNodeDialer struct {
	embeddedSetup EmbeddedSetupNode
	relayCache    *RSNRelayCache        // cached RSN relay peers (may be nil)
	tm            *transport.Manager    // for finding relay transports (may be nil)
	setupRPCMux   *transport.VStreamMux // virtual stream mux for RSN RPC (may be nil)

	// srcCascade injects RSN-signed cascades down this visor's own transports. It is nil
	// without a transport manager (e.g. NewSetupNodeDialer).
	srcCascade *CascadeBuilder

	// cascadeOrigin handles the outermost cascade layer locally and relays the rest to the
	// first hop. The router sets it at Serve time, nil until then.
	cascadeOrigin cascadeOriginProcessor

	// batcher sends concurrent sibling dials to one exit as one setup request. nil disables it,
	// as for the embedded RSN, which has no round trip to save.
	batcher *setupBatcher

	// cascade counts how route setups went, per path the request took.
	cascade cascadeCounters
}

// SetCascadeOrigin wires in the visor's CascadeHandler as origin processor. The router
// calls it at Serve time.
func (d *setupNodeDialer) SetCascadeOrigin(p cascadeOriginProcessor) {
	d.cascadeOrigin = p
}

// cascadeEnabled reports whether this dial uses source-driven cascade. It needs a builder
// and processor and no WithForceLegacyRouteSetup.
func (d *setupNodeDialer) cascadeEnabled(ctx context.Context) bool {
	return d.srcCascade != nil && d.cascadeOrigin != nil && !forceLegacyRouteSetup(ctx)
}

// CascadeAckRegistry exposes the source builder's ack registry so the router's
// CascadeHandler can deliver ACKs to it. It is nil without a builder.
func (d *setupNodeDialer) CascadeAckRegistry() *ackRegistry {
	if d.srcCascade == nil {
		return nil
	}
	return d.srcCascade.AckRegistry()
}

// NewSetupNodeDialer returns a wrapper for (*Client).DialRouteGroup.
func NewSetupNodeDialer() RouteGroupDialer {
	return &setupNodeDialer{}
}

// NewSetupNodeDialerFull returns a dialer with embedded RSN, relay, DMSG and cascade.
// forceLegacy (the default, a cascade multihop bug) leaves cascade nil.
func NewSetupNodeDialerFull(embedded EmbeddedSetupNode, relayCache *RSNRelayCache, tm *transport.Manager, forceLegacy bool) RouteGroupDialer {
	var mux *transport.VStreamMux
	var srcCascade *CascadeBuilder
	if tm != nil {
		log := logging.MustGetLogger("setup_rpc_mux")
		mux = transport.NewVStreamMux(tm, routing.SetupRPCPacket, log)
		tm.SetSetupRPCHandler(mux.HandlePacket)
		// Source cascade builder is send-only (zero rsnSK) and its ack registry is shared with the
		// router at Serve time.
		if !forceLegacy {
			srcCascade = NewSourceCascadeBuilder(logging.MustGetLogger("cascade_source"), tm, nil)
		} else {
			log.Info("Source-driven cascade disabled (default): using legacy setup-node dialing for every route")
		}
	}
	d := &setupNodeDialer{
		embeddedSetup: embedded,
		relayCache:    relayCache,
		tm:            tm,
		setupRPCMux:   mux,
		srcCascade:    srcCascade,
	}
	// Batching only helps with a per-request round trip, so an embedded RSN keeps sending
	// singles.
	if embedded == nil {
		d.batcher = newSetupBatcher()
	}
	return d
}

// Dial dials RouteGroup and returns the connected setup node's public key.
// If an embedded setup-node is configured, it is used first.
func (d *setupNodeDialer) Dial(
	ctx context.Context,
	log *logging.Logger,
	dmsgC *dmsg.Client,
	setupNodes []cipher.PubKey,
	req routing.BidirectionalRoute,
) (routing.EdgeRules, cipher.PubKey, error) {
	// Try batched setup first, parking for setup.batch_window. An unsupporting node falls
	// through to single requests. Cascade skips batching as it has no per-hop RPCs.
	if d.batcher != nil && !d.cascadeEnabled(ctx) && dmsgC != nil {
		rules, node, err := d.batcher.dial(ctx, log, dmsgC, setupNodes, req, sendBatchOverSetupClient)
		switch {
		case err == nil:
			return rules, node, nil
		case errors.Is(err, errBatchUnsupported):
			log.Debug("Setup node lacks batched route setup; falling back to a single request")
		case ctx.Err() != nil:
			return routing.EdgeRules{}, cipher.PubKey{}, err
		default:
			// A failed batch still gets the single-request retry, so batching is never a new failure
			// mode.
			log.WithError(err).Debug("Batched route setup failed; retrying as a single request")
		}
	}

	// Try embedded setup-node first if available
	if d.embeddedSetup != nil {
		log.Debug("Using embedded route setup-node")
		rules, err := d.embeddedSetup.CreateRouteGroup(ctx, req)
		if err != nil {
			log.WithError(err).Warn("Embedded route setup-node failed, falling back to remote setup-nodes")
		} else {
			return rules, d.embeddedSetup.PK(), nil
		}
	}

	// Try transport-based relay to RSN (avoids DMSG dependency).
	// Check for a direct "setup" transport or a relay through a neighbor.
	if d.tm != nil && d.relayCache != nil {
		for _, sPK := range setupNodes {
			// Try direct "setup" transport first.
			if tp := FindDirectRSNTransport(sPK, d.tm); tp != nil {
				log.WithField("rsn", sPK.String()).Debug("Using direct setup transport to RSN")
				rules, relayErr := d.dialViaTransport(ctx, log, tp, req)
				if relayErr == nil {
					return rules, sPK, nil
				}
				log.WithError(relayErr).Debug("Direct setup transport to RSN failed")
			}

			// Try relay through a neighbor.
			tp, relayPK, relayErr := d.relayCache.FindRelayTransport(ctx, sPK, d.tm)
			if relayErr == nil {
				log.WithField("rsn", sPK.String()).
					WithField("relay", relayPK.String()).
					Debug("Trying relay to RSN via neighbor")
				rules, relayErr := d.dialViaTransport(ctx, log, tp, req)
				if relayErr == nil {
					return rules, sPK, nil
				}
				log.WithError(relayErr).Debug("Relay to RSN via neighbor failed")
			}
		}
	}

	// Fall back to remote setup-nodes via DMSG.
	client, err := NewSetupClient(ctx, log, dmsgC, setupNodes)
	if err != nil {
		return routing.EdgeRules{}, cipher.PubKey{}, err
	}

	connectedNode := client.ConnectedNode()

	defer func() {
		if err := client.Close(); err != nil {
			// Only log unexpected close errors (closed pipe is expected during cleanup)
			if !errors.Is(err, io.ErrClosedPipe) {
				log.WithError(err).Debug("Setup client close returned error")
			}
		}
	}()

	// While connected via DMSG, fetch and cache the RSN's relay peers
	// so future requests can use transport relay instead of DMSG.
	if d.relayCache != nil {
		peers, relayErr := client.FetchRelayPeers(ctx)
		if relayErr == nil && len(peers) > 0 {
			d.relayCache.Update(connectedNode, peers)
		}
	}

	// Prefer the source cascade so the RSN need not dial hops over dmsg. It falls back to
	// DialRouteGroup, and forceLegacyRouteSetup skips it.
	if d.cascadeEnabled(ctx) {
		rules, cascErr := runSourceCascade(ctx, log, client.RPCClient(), d.cascadeOrigin, req)
		if cascErr == nil {
			d.cascade.okDmsg.Add(1)
			return rules, connectedNode, nil
		}
		if setupConnLost(cascErr) {
			// The connection to the setup node is gone, so a legacy request on
			// it cannot succeed. The dial's retry gets a fresh setup client.
			d.cascade.failedDmsg.Add(1)
			return routing.EdgeRules{}, cipher.PubKey{}, fmt.Errorf("route setup: %w", cascErr)
		}
		if !errors.Is(cascErr, errCascadeSignUnimplemented) {
			d.cascade.failedDmsg.Add(1)
			log.WithError(cascErr).Warn("Source-driven cascade failed, falling back to DMSG DialRouteGroup")
		} else {
			log.Debug("RSN lacks source-driven cascade RPCs (dmsg), falling back to DialRouteGroup")
		}
	}

	d.cascade.legacyDmsg.Add(1)
	resp, err := client.DialRouteGroup(ctx, req)
	if err != nil {
		return routing.EdgeRules{}, cipher.PubKey{}, fmt.Errorf("route setup: %w", err)
	}

	return resp, connectedNode, nil
}

// dialViaTransport sends a route setup RPC over a virtual stream on a transport.
// Uses SetupRPCPacket (route ID 0) to carry the RPC bidirectionally.
func (d *setupNodeDialer) dialViaTransport(
	ctx context.Context,
	log *logging.Logger,
	tp *transport.ManagedTransport,
	req routing.BidirectionalRoute,
) (routing.EdgeRules, error) {
	if d.setupRPCMux == nil {
		return routing.EdgeRules{}, fmt.Errorf("setup RPC mux not initialized")
	}

	log.WithField("remote", tp.Remote().String()).Debug("Dialing RSN via transport virtual stream")

	stream, err := d.setupRPCMux.DialOnTransport(tp)
	if err != nil {
		return routing.EdgeRules{}, fmt.Errorf("vstream dial: %w", err)
	}
	defer stream.Close() //nolint:errcheck

	rpcC := rpc.NewClient(stream)
	defer rpcC.Close() //nolint:errcheck

	// Prefer the source cascade. Fall back to DialRouteGroup if the RSN lacks CascadeSign* or
	// the caller forces the classic path.
	if d.cascadeEnabled(ctx) {
		rules, cascErr := runSourceCascade(ctx, log, rpcC, d.cascadeOrigin, req)
		if cascErr == nil {
			d.cascade.okTransport.Add(1)
			return rules, nil
		}
		if !errors.Is(cascErr, errCascadeSignUnimplemented) {
			d.cascade.failedTransport.Add(1)
			return routing.EdgeRules{}, cascErr
		}
		log.Debug("RSN lacks source-driven cascade RPCs (vstream), falling back to DialRouteGroup")
	}

	d.cascade.legacyTransport.Add(1)
	var rules routing.EdgeRules
	call := rpcC.Go("SetupRPCGateway.DialRouteGroup", req, &rules, nil)

	select {
	case <-ctx.Done():
		rpcC.Close() //nolint:errcheck,gosec
		return routing.EdgeRules{}, ctx.Err()
	case <-call.Done:
		if call.Error != nil {
			return routing.EdgeRules{}, call.Error
		}
		return rules, nil
	}
}

// setupConnLost reports whether err means the RPC connection to the setup node
// closed, as opposed to the setup node refusing the request.
func setupConnLost(err error) bool {
	return errors.Is(err, rpc.ErrShutdown) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
