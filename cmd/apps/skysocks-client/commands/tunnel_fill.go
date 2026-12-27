// Package commands cmd/apps/skysocks-client/commands/tunnel_fill.go c4-app-proxy
package commands

import (
	"context"
	"net"

	"github.com/skycoin/skywire/pkg/logging"
)

// tunnelFill dials tunnels 2..N in the background, so startup never blocks or fails on them.
// Keep it sequential, or each dial cannot avoid earlier tunnels' first hops.
type tunnelFill struct {
	ctx context.Context
	// tunnels is the requested --tunnels width, the first (already dialed)
	// tunnel included. Values below 2 make the fill a no-op.
	tunnels int64
	// dial is one diversify=true dial to the exit — the app's dialServer.
	dial func() (net.Conn, error)
	// add wraps a dialed conn as an ACTIVE tunnel of the live client.
	add func(net.Conn) error
	// wire hands the tunnels to the Client's re-dial and pool loops. It runs only after the fill,
	// so maybeRedial cannot race it for a slot.
	wire func()
	log  logging.FieldLogger
}

// start runs the fill on its own goroutine and returns immediately. The caller
// goes on to report Running and serve on the tunnel it already has.
func (f tunnelFill) start() { go f.run() }

// run dials tunnels 2..N in turn and skips failures. The Client's re-dial and pool fill retry,
// with backoff that spares the setup node (#4325).
func (f tunnelFill) run() {
	if f.wire != nil {
		defer f.wire()
	}
	live := 1
	for i := int64(1); i < f.tunnels; i++ {
		if f.ctx != nil && f.ctx.Err() != nil {
			return
		}
		extra, err := f.dial()
		if err != nil {
			f.logf().WithError(err).Warnf("tunnel %d/%d dial failed; continuing with %d tunnel(s)", i+1, f.tunnels, live)
			continue
		}
		if err := f.add(extra); err != nil {
			_ = extra.Close() //nolint:errcheck,gosec
			f.logf().WithError(err).Warnf("tunnel %d/%d dialed but could not join the session", i+1, f.tunnels)
			return
		}
		live++
	}
	switch {
	case live > 1:
		f.logf().Infof("skysocks-client: %d tunnels dialed with visor-side disjoint-path coordination — each extra tunnel is steered off the first-hop transports the earlier ones claimed (docs/mux_aggregation_rfc.md step 3). Tunnels that could not find a disjoint transport fall back to a shared path.", live)
	case f.tunnels > 1:
		f.logf().Warnf("Serving on 1 of %d tunnel(s): no further route to the exit could be dialed. The session is degraded, not failed — the re-dial and the standby pool keep looking in the background.", f.tunnels)
	}
}

// logf never returns nil, so a zero-value fill in a test logs nowhere instead of
// panicking.
func (f tunnelFill) logf() logging.FieldLogger {
	if f.log != nil {
		return f.log
	}
	l := logging.New()
	l.SetOutput(nopWriter{})
	return l
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }

// explicitRouteSelection reports --routed or --direct (a --route pin arrives as --routed). The
// app must honor these or fail, never substitute another route.
func explicitRouteSelection(cfg *clientConfig) bool {
	return cfg != nil && (cfg.routed || cfg.direct)
}

// firstTunnelGroupDecays is true only for the first tunnel of the default --tunnels, with no
// explicit route, which may fall back to the direct shortcut.
func firstTunnelGroupDecays(cfg *clientConfig, diversify, standby bool) bool {
	if cfg == nil || diversify || standby {
		return false
	}
	if explicitRouteSelection(cfg) {
		return false
	}
	return cfg.tunnels > 1
}
