// Package visor pkg/visor/embedded_route_setup.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// EmbeddedRouteSetup holds an embedded Route Setup Node, which has its own dmsg client and
// PK/SK. It takes setup requests on DmsgSetupPort and dials visors to set up routes.
type EmbeddedRouteSetup struct {
	dmsgC *dmsg.Client
	pk    cipher.PubKey
	log   *logging.Logger
	pool  *router.ClientPool // reuse DMSG connections across route setup requests

	// stats aggregates per-request success/failure metadata for the
	// RouteSetupStats RPC and `skywire-cli route rsn-stats` CLI.
	stats *setupmetrics.Collector
}

// Serve starts the route setup-node listener on DmsgSetupPort.
// This allows other visors to connect and request route setup.
func (ers *EmbeddedRouteSetup) Serve(ctx context.Context) error {
	const timeout = 2 * time.Minute

	// Initialize connection pool for reusing DMSG connections.
	dialer := router.WrapDmsgClient(ers.dmsgC)
	ers.pool = router.NewClientPool(dialer, router.DefaultPoolTTL)

	ers.log.WithField("dmsg_port", skyenv.DmsgSetupPort).Info("Starting embedded route setup-node listener")
	lis, err := ers.dmsgC.Listen(skyenv.DmsgSetupPort)
	if err != nil {
		return err
	}

	// Close listener when context is canceled
	go func() {
		<-ctx.Done()
		if err := lis.Close(); err != nil {
			ers.log.WithError(err).Warn("Embedded route setup-node listener closed with error")
		}
	}()

	// The porter watchdog is a safety net for leaked ephemeral ports.
	// The 5 minute max age matches the pool TTL.
	const porterMaxAge = 5 * time.Minute
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		var lastCount int
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				swept := ers.dmsgC.SweepStalePorterEntries(porterMaxAge)
				diag := ers.dmsgC.PorterDiag()
				delta := diag.Ephemeral - lastCount
				if diag.Ephemeral > 100 || delta > 0 || swept > 0 {
					ers.log.WithField("ephemeral", diag.Ephemeral).
						WithField("delta_60s", delta).
						WithField("swept", swept).
						WithField("pool_size", ers.pool.Size()).
						Warn("RSN porter watchdog")
				}
				lastCount = diag.Ephemeral
			}
		}
	}()

	ers.log.WithField("dmsg_port", skyenv.DmsgSetupPort).Info("Accepting route setup requests")
	// Use the pre-wired Collector so snapshots include every attempt on the listener.
	var metrics setupmetrics.Metrics = setupmetrics.NewEmpty()
	if ers.stats != nil {
		metrics = ers.stats
	}

	// Each request can hold about 12 ephemeral ports while dialing, so 128 requests stay
	// within the 16K porter range. A cap of 32 dropped legitimate requests.
	const maxConcurrent = 128
	sem := make(chan struct{}, maxConcurrent)

	// Stays dmsg-only. This RSN has no transport manager, and the skywire networker keys to
	// v.conf.PK, so a skynet listener would fail or shadow the visor's own port.

	for {
		conn, err := lis.AcceptStream()
		if err != nil {
			// Check if context was canceled or entity closed (normal shutdown)
			if ctx.Err() != nil || errors.Is(err, dmsg.ErrEntityClosed) {
				ers.log.Debug("Embedded route setup-node listener stopped")
				return nil
			}
			ers.log.WithError(err).Warn("Failed to accept stream on route setup-node")
			return err
		}

		reqPK := conn.RemoteAddr().(dmsg.Addr).PK
		ers.log.WithField("remote_pk", reqPK).Debug("Accepted route setup request")

		gw := &router.SetupRPCGateway{
			Metrics: metrics,
			Ctx:     ctx,
			Conn:    conn,
			ReqPK:   reqPK,
			Dialer:  router.WrapDmsgClient(ers.dmsgC),
			Pool:    ers.pool,
			Timeout: timeout,
		}

		rpcS := rpc.NewServer()
		if err := router.RegisterSetupRPCGateway(rpcS, "SetupRPCGateway", gw); err != nil {
			ers.log.WithError(err).Error("Failed to register RPC gateway")
			conn.Close() //nolint:errcheck,gosec
			continue
		}

		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			conn.Close() //nolint:errcheck,gosec
			return nil
		default:
			ers.log.Warn("Route setup request dropped: concurrency limit reached")
			if ers.stats != nil {
				ers.stats.RecordConcurrencyDrop()
			}
			conn.Close() //nolint:errcheck,gosec
			continue
		}

		go func() {
			defer func() { <-sem }()
			conn.SetDeadline(time.Now().Add(timeout + 10*time.Second)) //nolint:errcheck,gosec
			rpcS.ServeConn(conn)
		}()
	}
}

// CreateRouteGroup creates a route group by directly calling the setup-node logic.
// This bypasses the need to dial a remote setup-node over dmsg.
func (ers *EmbeddedRouteSetup) CreateRouteGroup(ctx context.Context, biRt routing.BidirectionalRoute) (routing.EdgeRules, error) {
	const timeout = 2 * time.Minute

	ers.log.WithField("src", biRt.Desc.SrcPK()).WithField("dst", biRt.Desc.DstPK()).
		Debug("Creating route group via embedded setup-node")

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialer := router.WrapDmsgClient(ers.dmsgC)
	// Share the listener's Collector so local self-dials show up in the same snapshot.
	var metrics setupmetrics.Metrics = setupmetrics.NewEmpty()
	if ers.stats != nil {
		metrics = ers.stats
	}

	return router.CreateRouteGroup(ctx, dialer, nil, nil, biRt, metrics)
}

// Stats returns the current collector snapshot, or a zero value if stats are disabled.
func (ers *EmbeddedRouteSetup) Stats() setupmetrics.StatsSnapshot {
	if ers.stats == nil {
		return setupmetrics.StatsSnapshot{}
	}
	return ers.stats.Snapshot()
}

// ResetStats clears all counters and ring buffers of the route setup-node's collector.
func (ers *EmbeddedRouteSetup) ResetStats() {
	if ers.stats != nil {
		ers.stats.Reset()
	}
}

// PK returns the public key of the embedded route setup-node.
func (ers *EmbeddedRouteSetup) PK() cipher.PubKey {
	return ers.pk
}

// DmsgClient returns the dmsg client used by the embedded route setup-node.
func (ers *EmbeddedRouteSetup) DmsgClient() *dmsg.Client {
	return ers.dmsgC
}
