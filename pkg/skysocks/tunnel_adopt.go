// Package skysocks pkg/skysocks/tunnel_adopt.go c4-app-proxy
//
// App half of leg adoption (router/leg_adopt.go): turn a leg reserve back into a tunnel by
// dialing with its name. Any failure falls back to promoting or dialing.
package skysocks

import (
	"net"
	"sort"
	"time"

	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

// legReserve is one reserve as the snapshot shows it: the far-end port that
// names it, and its route RTT when the visor measured one.
type legReserve struct {
	port  uint16
	rttMs float64
	rttOK bool
}

// rank is the reserve on promoteBestStandby's scale: never benched (it has
// carried nothing to time out), stale when there is no RTT, then the RTT.
func (r legReserve) rank() standbyRank {
	if !r.rttOK {
		return standbyRank{0, 1, 0}
	}
	return standbyRank{0, 0, r.rttMs}
}

// reservesFrom lists the snapshot's live leg reserves, best first.
func reservesFrom(snap proxystatus.Snapshot) []legReserve {
	var out []legReserve
	for _, t := range snap.Tunnels {
		if !t.LegReserve || t.RemotePort == 0 {
			continue
		}
		r, alive := legReserve{port: t.RemotePort}, true
		for _, l := range t.Legs {
			alive = alive && l.Alive
			if l.RouteLatencyMS > 0 {
				r.rttMs, r.rttOK = l.RouteLatencyMS, true
			}
		}
		if alive {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].rank().less(out[j].rank()) })
	return out
}

// tunnelAdoptReserves is the live toggle (tunnel.adopt_reserves).
func tunnelAdoptReserves() bool { return skysettings.Bool(skysettings.TunnelAdoptReserves) }

// tunnelAdoptRefusedHold is how long a failed adoption keeps the client from
// trying another (tunnel.adopt_refused_hold).
func tunnelAdoptRefusedHold() time.Duration {
	return skysettings.Dur(skysettings.TunnelAdoptRefusedHold)
}

// adoptableLocked reports whether an adoption may be tried now: wired, on,
// something to adopt, and no refusal hold running. The caller holds redialMu.
func (c *Client) adoptableLocked() bool {
	return c.adoptFn != nil && len(c.reserves) > 0 && tunnelAdoptReserves() &&
		!time.Now().Before(c.adoptHeldUntil)
}

// holdAdoption stops adoptions for tunnel.adopt_refused_hold, since a refusal is a
// property of the exit and every other reserve would be refused too.
func (c *Client) holdAdoption(port uint16, err error) {
	hold := tunnelAdoptRefusedHold()
	c.redialMu.Lock()
	c.adoptHeldUntil = time.Now().Add(hold)
	c.redialMu.Unlock()
	if c.appCl != nil {
		c.appCl.Log().Infof("Adopting leg reserve :%d failed (%v); no adoption to this exit for %s", port, err, hold)
	}
}

// SetReserveAdopt wires the app's adopting dial: a dial to the exit's service
// port that names the reserve by its far-end port.
func (c *Client) SetReserveAdopt(fn func(port uint16) (net.Conn, error)) {
	c.redialMu.Lock()
	c.adoptFn = fn
	c.redialMu.Unlock()
}

// noteReserves installs the reserves the latest snapshot shows.
func (c *Client) noteReserves(rs []legReserve) {
	c.redialMu.Lock()
	c.reserves = rs
	c.redialMu.Unlock()
}

// bestReserve is the reserve an adoption would take, without taking it.
func (c *Client) bestReserve() (legReserve, bool) {
	c.redialMu.Lock()
	defer c.redialMu.Unlock()
	if !c.adoptableLocked() {
		return legReserve{}, false
	}
	return c.reserves[0], true
}

// takeReserve pops the best reserve and its adopting dial. It is taken either way, and a
// failed one is not retried until a later snapshot shows it again.
func (c *Client) takeReserve() (legReserve, func(uint16) (net.Conn, error), bool) {
	c.redialMu.Lock()
	defer c.redialMu.Unlock()
	if !c.adoptableLocked() {
		return legReserve{}, nil, false
	}
	r := c.reserves[0]
	c.reserves = c.reserves[1:]
	return r, c.adoptFn, true
}

// reserveBeatsStandby reports whether the best reserve ranks at least as well
// as the best own standby — or there is no own standby at all.
func (c *Client) reserveBeatsStandby() bool {
	r, ok := c.bestReserve()
	if !ok {
		return false
	}
	c.sessionsMu.Lock()
	best, k := c.bestStandbyLocked(time.Now())
	c.sessionsMu.Unlock()
	return best == nil || !k.less(r.rank())
}

// maybeAdoptReserve starts one background adoption and reports whether it did. A failed one
// fills the slot the old way at once (fillAfterFailedAdopt).
func (c *Client) maybeAdoptReserve(reason string) bool {
	if _, ok := c.bestReserve(); !ok {
		return false
	}
	if !c.adoptInFlight.CompareAndSwap(false, true) {
		return false
	}
	go func() {
		ok := c.runAdopt(reason)
		// Released BEFORE the fallback: the re-dial stands down while an
		// adoption is in flight.
		c.adoptInFlight.Store(false)
		if !ok {
			c.fillAfterFailedAdopt(reason)
		}
	}()
	return true
}

// fillAfterFailedAdopt is what the active set does when an adoption did not
// land and it is still short: promote an own standby, and with none, dial.
func (c *Client) fillAfterFailedAdopt(reason string) {
	target, _ := c.tunnelTarget()
	if c.activeLiveCount() >= target {
		return
	}
	if c.promoteBestStandby(reason+"; the leg reserve was not adopted") != nil {
		return
	}
	c.maybeRedial(c.liveSessionCount())
}

// adoptReserve is one adoption on the caller's goroutine (the re-dial runs
// on its own already).
func (c *Client) adoptReserve(reason string) bool {
	if !c.adoptInFlight.CompareAndSwap(false, true) {
		return false
	}
	defer c.adoptInFlight.Store(false)
	return c.runAdopt(reason)
}

// runAdopt dials the best reserve and adds the result as an ACTIVE tunnel.
func (c *Client) runAdopt(reason string) bool {
	r, fn, ok := c.takeReserve()
	if !ok {
		return false
	}
	conn, err := fn(r.port)
	if err != nil {
		c.holdAdoption(r.port, err)
		return false
	}
	s, err := c.addTunnelSession(conn, false)
	if err != nil {
		_ = conn.Close() //nolint:errcheck,gosec
		return false
	}
	c.noteTunnel(s, router.MuxEventTunnelPromoted, reason+"; adopted a leg reserve", TunnelRoleActive)
	if c.appCl != nil {
		c.appCl.Log().Infof("Adopted leg reserve :%d as an active tunnel (%s); %d active of %d held",
			r.port, reason, c.activeLiveCount(), c.liveSessionCount())
	}
	return true
}
