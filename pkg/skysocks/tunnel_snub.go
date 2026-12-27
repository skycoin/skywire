// Package skysocks pkg/skysocks/tunnel_snub.go c4-app-proxy — the per-TUNNEL snub, borrowed
//
// Snubbing, from BitTorrent. A tunnel with work but no byte or ack past its bound has its
// chunks re-issued, then gets one probe chunk. An all-silent active set snubs none.
package skysocks

import (
	"fmt"
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/router"
)

const (
	// tunnelReorderWedgeClear is the longest measured receive-side reorder wedge on a live
	// tunnel (pkg/router/reorder.go). Nothing reaches the app during it.
	tunnelReorderWedgeClear = 16500 * time.Millisecond
	// tunnelSnubAfter is the no-progress bound. It stays above tunnelReorderWedgeClear, or a
	// wedged live tunnel is snubbed and its chunks are sent twice.
	tunnelSnubAfter = 20 * time.Second
	// tunnelSnubHold is how long it then sits out before the one-chunk re-try.
	tunnelSnubHold = 10 * time.Second
	// tunnelSnubRTTFloor multiplies the tunnel's smoothed RTT into a floor under
	// the bound, so a far tunnel is judged on ITS round trip and not the rig's.
	tunnelSnubRTTFloor = 2
)

// Compile-time guard that tunnelSnubAfter stays above the longest reorder-wedge clear, as
// a negative difference does not convert.
const _ = uint(tunnelSnubAfter - tunnelReorderWedgeClear)

// TunnelRoleSnubbed is a snubbed tunnel's role in the visor's mux view (`proxy mux info`).
// It shares the active/standby field, as the bench reads one label per tunnel.
const TunnelRoleSnubbed = "snubbed"

// --- the meter's snub half -------------------------------------------------

// startWork marks one more chunk outstanding. The 0 to 1 step stamps the work clock, so an
// idle tunnel is not snubbed by its first chunk before a round trip.
func (m *tunnelMeter) startWork(now time.Time) {
	if m == nil {
		return
	}
	if m.outstanding.Add(1) == 1 {
		m.workAt.Store(now.UnixNano())
	}
}

// endWork releases one outstanding chunk or slot.
func (m *tunnelMeter) endWork() {
	if m == nil {
		return
	}
	if n := m.outstanding.Add(-1); n < 0 {
		m.outstanding.Store(0)
	}
}

// outstandingWork is how many chunks or upload slots the tunnel holds.
func (m *tunnelMeter) outstandingWork() int {
	if m == nil {
		return 0
	}
	n := m.outstanding.Load()
	if n < 0 {
		return 0
	}
	return int(n)
}

// noteChunkByte records a chunk body byte arriving. Any chunk's byte counts for the tunnel,
// which makes the rule queue-aware.
func (m *tunnelMeter) noteChunkByte(now time.Time) {
	if m == nil {
		return
	}
	m.lastByteAt.Store(now.UnixNano())
	m.probing.Store(false)
}

// noteUploadAck records an upload ack or completed body write. A write completes only when
// the peer's receive window has room, so it is evidence about the far end.
func (m *tunnelMeter) noteUploadAck(now time.Time) {
	if m == nil {
		return
	}
	m.lastAckAt.Store(now.UnixNano())
	m.probing.Store(false)
}

// sinceProgress is time without a byte or ack, measured from the later of last progress
// and the start of the current work.
func (m *tunnelMeter) sinceProgress(now time.Time) time.Duration {
	last := m.lastByteAt.Load()
	if a := m.lastAckAt.Load(); a > last {
		last = a
	}
	if w := m.workAt.Load(); w > last {
		last = w
	}
	if last == 0 {
		return 0
	}
	if d := now.Sub(time.Unix(0, last)); d > 0 {
		return d
	}
	return 0
}

// snubBound is the tunnel's no-progress bound: the knob, floored at
// tunnelSnubRTTFloor x its smoothed RTT.
func (m *tunnelMeter) snubBound() time.Duration {
	bound := setTunnelSnubAfter()
	if rtt, ok := m.rtt(); ok {
		if floor := time.Duration(tunnelSnubRTTFloor * rtt * float64(time.Millisecond)); floor > bound {
			bound = floor
		}
	}
	return bound
}

// snubChan is closed while snubbed. In-flight chunks abort as errTunnelSnubbed and retry
// elsewhere without charging budget.
func (m *tunnelMeter) snubChan() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snubC == nil {
		m.snubC = make(chan struct{})
	}
	return m.snubC
}

// snub puts the tunnel out of the picks until now+hold and unblocks everything
// in flight on it. Reports false when it was already snubbed.
func (m *tunnelMeter) snub(now time.Time, hold time.Duration) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snubUntil.Load() > 0 {
		return false
	}
	m.snubUntil.Store(now.Add(hold).UnixNano())
	if m.snubC == nil {
		m.snubC = make(chan struct{})
	}
	close(m.snubC)
	return true
}

// unsnub returns the tunnel to the picks in PROBING state: the picker will
// offer it one chunk and no more until that chunk produces a byte.
func (m *tunnelMeter) unsnub() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snubUntil.Load() == 0 {
		return false
	}
	m.snubUntil.Store(0)
	m.probing.Store(true)
	m.workAt.Store(0)
	m.lastByteAt.Store(0)
	m.lastAckAt.Store(0)
	m.snubC = make(chan struct{})
	return true
}

// isSnubbed reports whether the tunnel is currently snubbed.
func (m *tunnelMeter) isSnubbed() bool { return m != nil && m.snubUntil.Load() > 0 }

// snubSitOut reports whether the picker must skip this tunnel: it is snubbed,
// or it is on its one-chunk probe and already holds that chunk.
func (m *tunnelMeter) snubSitOut() bool {
	if m == nil {
		return false
	}
	if m.snubUntil.Load() > 0 {
		return true
	}
	return m.probing.Load() && m.outstandingWork() > 0
}

// --- the decision ----------------------------------------------------------

// snubView is one tunnel's input to the snub decision. Kept as plain data so
// the table below is a unit test and not a rig row.
type snubView struct {
	active      bool          // live, and not sitting in the standby pool
	outstanding int           // chunks or upload slots the tunnel holds
	since       time.Duration // since its last byte/ack, or since the work began
	bound       time.Duration // its no-progress bound
	snubbed     bool
	holdLeft    time.Duration // what remains of its snub hold
}

// planSnubs decides which tunnels are snubbed or unsnubbed this tick. If every active
// tunnel is a candidate it snubs none, as the fault is not a tunnel's.
func planSnubs(views []snubView) (snub, unsnub []int) {
	actives, snubbedActives := 0, 0
	for _, v := range views {
		if !v.active {
			continue
		}
		actives++
		if v.snubbed {
			snubbedActives++
		}
	}
	for i, v := range views {
		if !v.active {
			continue
		}
		if v.snubbed {
			if v.holdLeft <= 0 {
				unsnub = append(unsnub, i)
			}
			continue
		}
		if v.outstanding > 0 && v.bound > 0 && v.since >= v.bound {
			snub = append(snub, i)
		}
	}
	if len(snub)+snubbedActives >= actives {
		snub = nil
	}
	return snub, unsnub
}

// evaluateSnubs applies planSnubs to the live tunnels on the keepalive loop.
func (c *Client) evaluateSnubs(now time.Time) {
	sessions, meters := c.snubSnapshot()
	if len(sessions) == 0 {
		return
	}
	views := make([]snubView, len(sessions))
	for i, s := range sessions {
		m := meters[i]
		if s == nil || s.IsClosed() || m == nil {
			continue
		}
		views[i] = snubView{
			active:      !c.Standby(s),
			outstanding: m.outstandingWork(),
			since:       m.sinceProgress(now),
			bound:       m.snubBound(),
			snubbed:     m.isSnubbed(),
		}
		if until := m.snubUntil.Load(); until > 0 {
			views[i].holdLeft = time.Unix(0, until).Sub(now)
		}
	}
	toSnub, toUnsnub := planSnubs(views)
	hold := setTunnelSnubHold()
	for _, i := range toSnub {
		m := meters[i]
		if !m.snub(now, hold) {
			continue
		}
		reason := fmt.Sprintf("snub: %d chunk(s) outstanding and no byte or ack for %s (bound %s); re-issuing them elsewhere",
			views[i].outstanding, views[i].since.Round(100*time.Millisecond), views[i].bound)
		if c.appCl != nil {
			c.appCl.Log().Warnf("Tunnel snubbed — %s", reason)
		}
		c.noteTunnel(sessions[i], router.MuxEventTunnelSnubbed, reason, TunnelRoleSnubbed)
	}
	for _, i := range toUnsnub {
		if !meters[i].unsnub() {
			continue
		}
		reason := fmt.Sprintf("snub hold of %s served; re-trying it with one chunk", hold)
		c.noteTunnel(sessions[i], router.MuxEventTunnelUnsnubbed, reason, TunnelRoleActive)
	}
}

// snubSnapshot copies the tunnel set and its meters together under one hold, so
// the two halves cannot come from different instants.
func (c *Client) snubSnapshot() ([]*yamux.Session, []*tunnelMeter) {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	sessions := make([]*yamux.Session, len(c.sessions))
	meters := make([]*tunnelMeter, len(c.sessions))
	copy(sessions, c.sessions)
	for i, s := range c.sessions {
		meters[i] = c.recvStamp[s]
	}
	return sessions, meters
}

// snubTick is half the bound, so a tunnel is snubbed within one tick of crossing it, with
// a floor so a small bound cannot spin the loop.
func snubTick() time.Duration {
	d := max(setTunnelSnubAfter()/2, 250*time.Millisecond)
	return d
}
