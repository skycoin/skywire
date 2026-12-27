// Package skysocks pkg/skysocks/client_live_ops.go c4-app-proxy
//
// Tunnel operations a live knob change needs on held tunnels, plus cutTunnel. Shape knobs
// are met by promoting and parking, with no dialing or waiting.
package skysocks

import (
	"fmt"
	"math"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
)

// reconcileActiveSet moves the active set to the target by promoting or parking idle
// tunnels. It never dials or parks a tunnel carrying streams.
func (c *Client) reconcileActiveSet(reason string) {
	target, source := c.tunnelTarget()
	if target < 1 {
		return
	}
	why := shapeReason(target, source, reason)
	bound := len(c.snapshotSessions()) + 1
	for range bound {
		active := c.activeLiveCount()
		switch {
		case active < target:
			c.clearDraining()
			// An adoption in flight is filling ONE slot (and fills it the old
			// way itself if it fails); any further shortfall is promoted now.
			inflight := c.adoptInFlight.Load()
			if inflight && active+1 >= target {
				return
			}
			// A leg reserve at least as good as the best own standby becomes the
			// tunnel (tunnel_adopt.go).
			if !inflight && c.reserveBeatsStandby() && c.maybeAdoptReserve(why) {
				continue
			}
			if c.promoteBestStandby(why) == nil {
				if !inflight {
					c.maybeAdoptReserve(why)
				}
				return // nothing held to promote; the pool fill grows it
			}
		case active > target:
			worst := c.worstIdleActive()
			if worst == nil {
				// All surplus tunnels are carrying streams, so stop feeding them and park later.
				c.markDraining(target, reason)
				return
			}
			if !c.parkTunnel(worst, why) {
				return
			}
		default:
			c.clearDraining()
			return
		}
	}
}

// worstIdleActive returns the idle active tunnel with the highest RTT, or nil. It skips
// tunnelCandidates, which would hide the stale tunnels to drop first.
func (c *Client) worstIdleActive() *yamux.Session {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	var worst *yamux.Session
	worstRTT := -1.0
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() || c.standby[s] {
			continue
		}
		if s.NumStreams() > 0 {
			continue
		}
		rtt, ok := c.meterRTTLocked(s)
		if !ok {
			rtt = math.MaxFloat64 // never measured: the least evidence of anything
		}
		if worst == nil || rtt > worstRTT {
			worst, worstRTT = s, rtt
		}
	}
	return worst
}

// maybePoolShrink gives up standby tunnels above the pool ceiling, worst RTT first. Active
// ones are never retired for it, though the ceiling includes them.
func (c *Client) maybePoolShrink() {
	if setPoolFreeze() {
		return
	}
	c.redialMu.Lock()
	poolMax := c.poolCeilingLocked()
	c.redialMu.Unlock()
	if poolMax <= 0 {
		return
	}
	for {
		held := c.liveSessionCount()
		if held <= poolMax {
			return
		}
		s := c.worstStandby()
		if s == nil {
			return // everything above the ceiling is active
		}
		if !c.retireTunnel(s, fmt.Sprintf("pool shrink: %d held, ceiling %d", held, poolMax)) {
			return
		}
	}
}

// worstStandby is the standby tunnel the pool gives up first: the one with the
// highest RTT, and before any of them one that has never been measured.
func (c *Client) worstStandby() *yamux.Session {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	var worst *yamux.Session
	worstRTT := -1.0
	for _, s := range c.sessions {
		if s == nil || s.IsClosed() || !c.standby[s] {
			continue
		}
		rtt, ok := c.meterRTTLocked(s)
		if !ok {
			rtt = math.MaxFloat64
		}
		if worst == nil || rtt > worstRTT {
			worst, worstRTT = s, rtt
		}
	}
	return worst
}

// meterRTTLocked reads a tunnel's smoothed RTT. sessionsMu must be held.
func (c *Client) meterRTTLocked(s *yamux.Session) (float64, bool) {
	m := c.recvStamp[s]
	if m == nil {
		return 0, false
	}
	return m.rtt()
}

// cutTunnel closes the tunnel dialed from port (the dst_port in `proxy mux info`), with
// normal failover. It reports whether one was found.
func (c *Client) cutTunnel(port routing.Port) bool {
	if port == 0 {
		return false
	}
	var target *yamux.Session
	c.sessionsMu.Lock()
	for s, m := range c.recvStamp {
		if m != nil && m.port == port {
			target = s
			break
		}
	}
	c.sessionsMu.Unlock()
	if target == nil {
		if c.appCl != nil {
			c.appCl.Log().Warnf("Asked to cut the tunnel on port %d; no tunnel holds it (already gone?)", port)
		}
		return false
	}
	if c.appCl != nil {
		c.appCl.Log().Infof("Cutting the tunnel on port %d at the operator's request", port)
	}
	return c.retireTunnel(target, "operator: tunnel cut")
}

// consumedTunnel drops the tunnel on port whose chain the router re-homed as a mux leg.
// Unlike a death it arms no re-dial or fill (docs/design/leg-rehome.md).
func (c *Client) consumedTunnel(port routing.Port) bool {
	if port == 0 {
		return false
	}
	var target *yamux.Session
	c.sessionsMu.Lock()
	for s, m := range c.recvStamp {
		if m != nil && m.port == port {
			target = s
			break
		}
	}
	c.sessionsMu.Unlock()
	if target == nil {
		if c.appCl != nil {
			c.appCl.Log().Warnf("Told the tunnel on port %d was consumed; no tunnel holds it (already gone?)", port)
		}
		return false
	}
	if c.appCl != nil {
		c.appCl.Log().Infof("Tunnel on port %d was consumed: its chain is now a mux leg", port)
	}
	return c.retireTunnelAs(target, "consumed: its chain was re-homed as a mux leg",
		router.MuxEventTunnelConsumed, false)
}

// PoolFilter returns the peers a pool dial may not use and the required first-hop types,
// empty by default. It is read per dial so changes apply at once.
func (c *Client) PoolFilter() (excludePKs, requireTpTypes []string) {
	return poolExcludePKs(), poolRequireTpTypes()
}
