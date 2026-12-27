// Package skysocks pkg/skysocks/tunnel_prior.go c4-app-proxy — the capacity PRIOR a tunnel
//
// Capacity priors for tunnels that have carried nothing yet, from the transports'
// ThroughputBps of their hops, read through the ProxyStatus RPC (pkg/proxystatus).
package skysocks

import (
	"time"

	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/routing"
)

// tunnelPriorRefresh is how often tunnel priors are re-read, the default of
// tunnel.prior_refresh. ThroughputBps moves slowly and the snapshot is large.
const tunnelPriorRefresh = 30 * time.Second

// legPriorBps is the minimum known transport throughput over a leg's hops, or 0.
// Unknown hops are skipped, since the visor's 0 means unknown and not slow.
func legPriorBps(leg proxystatus.Leg) float64 {
	best := 0.0
	for _, h := range leg.Hops {
		if h.ThroughputBps <= 0 {
			continue
		}
		if best == 0 || h.ThroughputBps < best {
			best = h.ThroughputBps
		}
	}
	return best
}

// tunnelPriorBps is the best prior among a tunnel's alive legs, or 0. Not the sum, as the
// mux would still have to earn that aggregate.
func tunnelPriorBps(t proxystatus.Tunnel) float64 {
	best := 0.0
	for _, leg := range t.Legs {
		if !leg.Alive {
			continue
		}
		if p := legPriorBps(leg); p > best {
			best = p
		}
	}
	return best
}

// capacityPriorsFrom reads priors from a snapshot, keyed by local route-group port.
// Tunnels without a port are dropped, as a misapplied prior is worse than none.
func capacityPriorsFrom(snap proxystatus.Snapshot) map[routing.Port]float64 {
	out := make(map[routing.Port]float64, len(snap.Tunnels))
	for _, t := range snap.Tunnels {
		if t.LocalPort == 0 {
			continue
		}
		if p := tunnelPriorBps(t); p > 0 {
			out[routing.Port(t.LocalPort)] = p
		}
	}
	return out
}

// applyCapacityPriors installs the priors. A live tunnel absent from the map has its prior
// cleared, so it is unknown rather than stale.
func (c *Client) applyCapacityPriors(priors map[routing.Port]float64) {
	c.sessionsMu.Lock()
	meters := make([]*tunnelMeter, 0, len(c.sessions))
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() {
			continue
		}
		if m := c.recvStamp[s]; m != nil {
			meters = append(meters, m)
		}
	}
	c.sessionsMu.Unlock()
	for _, m := range meters {
		m.setPrior(priors[m.port])
	}
}

// pullCapacityPriors refreshes priors at most once per tunnel.prior_refresh, on the RTT
// tick. It does nothing without an app RPC (wasm, tests).
func (c *Client) pullCapacityPriors(now time.Time) {
	if c.appProxyStatus == nil {
		return
	}
	if !c.priorsAt.IsZero() && now.Sub(c.priorsAt) < setTunnelPriorRefresh() {
		return
	}
	c.priorsAt = now
	snap, err := c.appProxyStatus()
	if err != nil {
		if c.appCl != nil {
			c.appCl.Log().Debugf("Pulling tunnel capacity priors failed: %v", err)
		}
		return
	}
	c.applyCapacityPriors(capacityPriorsFrom(snap))
	// ...and the leg reserves an adoption can turn into a tunnel.
	c.noteReserves(reservesFrom(snap))
	// The snapshot also carries the router's target shape. An explicit mux.shape sets how many
	// tunnels must carry streams, so reconcile as soon as it moves.
	if c.applyShapeTarget(snap.ShapeTunnels, snap.ShapeSource) {
		c.reconcileActiveSet("mux.shape target changed")
	}
	// And the count of disjoint routes to the exit, which an auto-sized pool
	// follows (pool_auto.go).
	c.applyRouteBound(snap.DisjointRoutes)
}
