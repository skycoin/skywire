// Package router pkg/router/unidir.go c2-net-routing
package router

import (
	"cmp"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// Flip controller. Both ends measure absolute upload and download goodput and swap the leg
// classes so the heavy direction gets the mux, with hysteresis and cooldown.
const (
	unidirFlipIntervalDefault = 1 * time.Second // flip-controller tick cadence
	flipRatioDefault          = 2.0             // flip when the heavy direction ≥ this × the light one
	flipHysteresisDefault     = 3               // consecutive qualifying ticks before flipping
	flipCooldownTicksDefault  = 3               // ticks to hold after a flip before another
	flipMinGoodputDefault     = 8192.0          // bytes/sec floor — ignore near-idle noise
)

// Unidirectional selection (CapUniDir). The initiator sends on the direct leg and the
// acceptor on multihop legs unless flipped. With no matching leg any ready leg is used.

// setDirectional enables direction-based selection and records this end's role and group
// endpoints. Call once at handshake when CapUniDir is negotiated.
func (m *routeMux) setDirectional(initiator bool, dst, src cipher.PubKey) {
	m.legMu.Lock()
	m.directional = true
	m.initiator = initiator
	m.dstPK = dst
	m.srcPK = src
	m.legMu.Unlock()
}

// setFlipped swaps which leg class each direction uses and reports whether it changed. It
// is a no-op unless directional.
//
//nolint:unparam
func (m *routeMux) setFlipped(flipped bool) (changed bool) {
	m.legMu.Lock()
	if m.directional && m.flipped != flipped {
		m.flipped = flipped
		changed = true
	}
	m.legMu.Unlock()
	return changed
}

// isDirectional reports whether unidirectional send selection (CapUniDir) is
// active on this mux.
func (m *routeMux) isDirectional() bool {
	m.legMu.RLock()
	defer m.legMu.RUnlock()
	return m.directional
}

// dirState snapshots the unidirectional send-selection state (directional +
// current flip) under legMu for telemetry (MuxStats / visor state).
func (m *routeMux) dirState() (directional, flipped bool) {
	m.legMu.RLock()
	defer m.legMu.RUnlock()
	return m.directional, m.flipped
}

// setFlipPin applies or releases the operator's direction pin. A pin takes effect at once,
// and release keeps the mapping until the controller re-flips. No-op unless directional.
func (m *routeMux) setFlipPin(mode byte) {
	m.legMu.Lock()
	if !m.directional {
		m.legMu.Unlock()
		return
	}
	m.flipPin = mode
	m.legMu.Unlock()
	if mode != routing.DirectionAuto {
		m.setFlipped(mode == routing.DirectionPinFlipped)
	}
}

// flipPinMode snapshots the manual direction pin under legMu.
func (m *routeMux) flipPinMode() byte {
	m.legMu.RLock()
	defer m.legMu.RUnlock()
	return m.flipPin
}

// flipPinString renders a pin mode for telemetry: "auto" (controller in
// charge), "default" or "flipped" (operator-pinned mapping).
func flipPinString(mode byte) string {
	switch mode {
	case routing.DirectionPinDefault:
		return "default"
	case routing.DirectionPinFlipped:
		return "flipped"
	default:
		return "auto"
	}
}

// soleLegBlackHoleExempt skips reaping when the group receives on reverse legs, since the
// sole active leg may carry only uploads and would look black-holed.
func soleLegBlackHoleExempt(directional bool, aggRecvDelta uint64) bool {
	return directional && aggRecvDelta > uint64(routersettings.UnidirSoleBlackHoleExemptRecvFloor.Bytes()) //nolint:gosec
}

// dirConfig snapshots the directional state under legMu so the send path reads it
// once and then uses lock-free pure helpers (avoids re-locking legMu per leg).
func (m *routeMux) dirConfig() (directional, wantDirect bool, dst, src cipher.PubKey) {
	m.legMu.RLock()
	defer m.legMu.RUnlock()
	// This end sends on DIRECT legs when it is the forward sender: the initiator by
	// default, or the acceptor when flipped.
	wantDirect = m.initiator != m.flipped
	return m.directional, wantDirect, m.dstPK, m.srcPK
}

// legIsDirectTp reports whether tp is the group's direct leg. It is false when the mux is
// not directional.
func (m *routeMux) legIsDirectTp(tp *transport.ManagedTransport) bool {
	m.legMu.RLock()
	dst, src := m.dstPK, m.srcPK
	m.legMu.RUnlock()
	return legIsDirect(tp, dst, src)
}

// legIsDirect reports whether a leg's transport goes straight to a route-group
// endpoint (a 1-hop / direct leg) rather than through an intermediary.
func legIsDirect(tp *transport.ManagedTransport, dst, src cipher.PubKey) bool {
	if tp == nil {
		return false
	}
	r := tp.Remote()
	return r == dst || r == src
}

const (
	// dirMisplacedTicksWarn is how many samples in a row must be misplaced before
	// the warning, so frames in flight across a park or a flip are not a fault.
	dirMisplacedTicksWarn = 2
	// dirMisplacedShareDivisor tolerates 1/4 of the bytes on other legs, because
	// a retransmit takes the fastest active leg of either class.
	dirMisplacedShareDivisor = 4
)

// dirLegReceived is what one leg delivered over one data-progress sample.
type dirLegReceived struct {
	bytes   uint64
	direct  bool
	standby bool
	closed  bool
}

// downloadMisplacedBytes counts download bytes on legs the exit should have passed over,
// while a better one existed. Call it on the initiator.
func (m *routeMux) downloadMisplacedBytes(legs []dirLegReceived) uint64 {
	// The exit wants the class this end does not: multihop, or direct when flipped.
	_, uploadDirect, _, _ := m.dirConfig()
	wantDirect := !uploadDirect
	var classLeg, activeLeg bool
	for _, l := range legs {
		classLeg = classLeg || (!l.closed && l.direct == wantDirect)
	}
	wanted := func(l dirLegReceived) bool { return !classLeg || l.direct == wantDirect }
	for _, l := range legs {
		activeLeg = activeLeg || (!l.closed && !l.standby && wanted(l))
	}
	var misplaced uint64
	for _, l := range legs {
		if !wanted(l) || (m.legStateEnabled && activeLeg && l.standby) {
			misplaced += l.bytes
		}
	}
	return misplaced
}

// unidirFlipTick samples goodput and flips or reverts the mapping with hysteresis and
// cooldown. Only the unidir-flip goroutine may call it, as counters are unlocked.
func (m *routeMux) unidirFlipTick() (flipped, changed bool) {
	m.legMu.RLock()
	directional := m.directional
	initiator := m.initiator
	pinned := m.flipPin != routing.DirectionAuto
	m.legMu.RUnlock()
	if !directional {
		return m.flipped, false
	}
	// Operator pin: skip the goodput sampling entirely — flipStep enforces the
	// pinned mapping and keeps the hysteresis counters zeroed while dormant.
	if pinned {
		return m.flipStep(0, 0)
	}

	stats := m.snapshotLegs() // samples per-leg goodput EWMAs
	var up, down float64      // ABSOLUTE upload / download bytes/sec
	m.legMu.RLock()
	for i, s := range stats {
		if i < len(m.legs) && m.legs[i].standby {
			continue // active legs only
		}
		if initiator {
			// initiator's local send = upload, local recv = download
			up += s.GoodputUpBps
			down += s.GoodputDownBps
		} else {
			// acceptor's local send = download, local recv = upload
			up += s.GoodputDownBps
			down += s.GoodputUpBps
		}
	}
	m.legMu.RUnlock()
	return m.flipStep(up, down)
}

// flipStep applies one hysteresis step to absolute goodput, split out for testing. Only the
// flip goroutine may call it, as counters are unlocked.
func (m *routeMux) flipStep(up, down float64) (flipped, changed bool) {
	m.legMu.RLock()
	directional := m.directional
	cur := m.flipped
	pin := m.flipPin
	m.legMu.RUnlock()
	if !directional {
		return cur, false
	}
	// A manual pin stops the controller. Enforce it each tick and zero the counters so a
	// release starts clean.
	if pin != routing.DirectionAuto {
		m.flipUpHits, m.flipDownHits, m.flipCooldown = 0, 0, 0
		want := pin == routing.DirectionPinFlipped
		return want, m.setFlipped(want)
	}
	if m.flipCooldown > 0 {
		m.flipCooldown--
		return cur, false
	}

	switch {
	case up > float64(m.knBytes(routersettings.UnidirFlipMinGoodput)) && up >= m.knRatio(routersettings.UnidirFlipRatio)*down:
		m.flipUpHits++
		m.flipDownHits = 0
	case down > float64(m.knBytes(routersettings.UnidirFlipMinGoodput)) && down >= m.knRatio(routersettings.UnidirFlipRatio)*up:
		m.flipDownHits++
		m.flipUpHits = 0
	default:
		m.flipUpHits, m.flipDownHits = 0, 0
	}

	if !cur && m.flipUpHits >= m.knInt(routersettings.UnidirFlipHysteresis) && m.setFlipped(true) {
		m.flipCooldown = m.knInt(routersettings.UnidirFlipCooldownTicks)
		m.flipUpHits = 0
		return true, true
	}
	if cur && m.flipDownHits >= m.knInt(routersettings.UnidirFlipHysteresis) && m.setFlipped(false) {
		m.flipCooldown = m.knInt(routersettings.UnidirFlipCooldownTicks)
		m.flipDownHits = 0
		return false, true
	}
	return cur, false
}

// Forward fan-out under load. Upload widens from its one leg only while that window stays
// full, to siblings within fanout_max_skew latency (#5035, #5050), and releases when idle.
const (
	forwardFanoutEngageDefault  = 300 * time.Millisecond
	forwardFanoutReleaseDefault = 2 * time.Second
	forwardFanoutMaxSkewDefault = 2.0
)

// forwardFanout is the forward load meter and fan-out latch. Fields are atomic because the
// writer feeds it without the group's mu and the send path reads it.
type forwardFanout struct {
	on atomic.Bool
	// satSince is when the load episode began (0 for none), and lastSat is the latest
	// qualifying observation that the release interval counts from.
	satSince atomic.Int64
	lastSat  atomic.Int64
}

// forwardFanoutStep applies one observation to the latch. qualifies requires a band and
// load, and nowNano is UnixNano where 0 means no episode.
func (m *routeMux) forwardFanoutStep(nowNano int64, qualifies bool, engage, release time.Duration) (on, changed bool) {
	f := &m.fwdFan
	if qualifies {
		if f.satSince.Load() == 0 {
			f.satSince.Store(nowNano)
		}
		f.lastSat.Store(nowNano)
		if nowNano-f.satSince.Load() >= int64(engage) && f.on.CompareAndSwap(false, true) {
			return true, true
		}
		return f.on.Load(), false
	}
	// A rate-limited leg alternates between full and not, so an episode survives gaps shorter
	// than the release interval.
	last := f.lastSat.Load()
	if last == 0 || nowNano-last < int64(release) {
		return f.on.Load(), false
	}
	f.satSince.Store(0)
	if f.on.CompareAndSwap(true, false) {
		return false, true
	}
	return false, false
}

// forwardFanoutActive reports whether fanned out and expires the latch here, since a group
// that stops uploading stops calling waitSendWindow.
func (m *routeMux) forwardFanoutActive() bool {
	if !m.fwdFan.on.Load() {
		return false
	}
	on, changed := m.forwardFanoutStep(time.Now().UnixNano(), false,
		m.knDur(routersettings.UnidirFanoutEngage), m.knDur(routersettings.UnidirFanoutRelease))
	if changed {
		m.noteFanoutChange(false, "the forward direction has written nothing for the whole release interval — the upload is back on its single leg")
	}
	return on
}

// noteFanoutChange fires the fan-out callback (SetForwardFanoutFn), so a change
// of latch is a named mux event rather than only a rate that moved.
func (m *routeMux) noteFanoutChange(on bool, reason string) {
	if m.onForwardFanout != nil {
		m.onForwardFanout(on, m.confinedForwardIdx(), reason)
	}
}

// noteForwardLoad feeds the confined leg's window state to the latch. waitSendWindow calls
// it without the group's mu, after refreshing in-flight estimates.
func (m *routeMux) noteForwardLoad(legs []groupLeg) {
	if !m.forwardSender() || m.tpSelector == nil {
		return
	}
	idx := m.confinedForwardIdx()
	// Engaging reads window pressure but holding reads only demand, since fan-out relieves the
	// pressure and a pressure-held latch would release mid-upload.
	qualifies := idx >= 0 && len(m.forwardFanoutLegs(legs, idx)) > 0 &&
		(m.fwdFan.on.Load() || m.tpSelector.Saturated(idx))
	on, changed := m.forwardFanoutStep(time.Now().UnixNano(), qualifies,
		m.knDur(routersettings.UnidirFanoutEngage), m.knDur(routersettings.UnidirFanoutRelease))
	if !changed {
		return
	}
	if on {
		m.noteFanoutChange(true, fmt.Sprintf(
			"leg %d kept filling its send window for %v — the upload is now striding %d legs within %.1fx of its latency",
			idx, m.knDur(routersettings.UnidirFanoutEngage), len(m.forwardFanoutLegs(legs, idx)), m.knRatio(routersettings.UnidirFanoutMaxSkew)))
		return
	}
	m.noteFanoutChange(false, "the forward direction has written nothing for the whole release interval — the upload is back on its single leg")
}

// forwardFanoutLegs is the confined leg plus ready siblings of any class within
// fanout_max_skew latency, or nil. A wide skew stalls the reorder frontier (#5050).
func (m *routeMux) forwardFanoutLegs(legs []groupLeg, cur int) []int {
	if cur < 0 || cur >= len(legs) {
		return nil
	}
	cand := make([]int, 0, len(legs))
	cand = append(cand, cur)
	for idx := range legs {
		if idx == cur {
			continue
		}
		tp := legs[idx].tp
		if tp == nil || tp.Closed() || !m.legReadyAt(idx) {
			continue
		}
		cand = append(cand, idx)
	}
	if len(cand) < 2 {
		return nil
	}
	lat, measured := m.forwardLatencies(legs, cand)
	if !measured || lat[0] <= 0 {
		return nil
	}
	// Order the band fastest first. Round-robin gives a slow leg an equal share, so frames
	// arrive out of order and drain the yamux window above.
	ceil := lat[0] * m.knRatio(routersettings.UnidirFanoutMaxSkew)
	type bandLeg struct {
		idx int
		lat float64
	}
	ranked := []bandLeg{{cur, lat[0]}}
	for i := 1; i < len(cand); i++ {
		if lat[i] > 0 && lat[i] <= ceil {
			ranked = append(ranked, bandLeg{cand[i], lat[i]})
		}
	}
	if len(ranked) < 2 {
		return nil
	}
	slices.SortFunc(ranked, func(x, y bandLeg) int {
		return cmp.Compare(x.lat, y.lat)
	})
	band := make([]int, len(ranked))
	for i := range ranked {
		band[i] = ranked[i].idx
	}
	return band
}

// pickFanoutLeg returns a band leg for a forward frame, or -1 if all are full. It strides
// the band, since filling the primary first does not aggregate.
func (m *routeMux) pickFanoutLeg(legs []groupLeg, payload []byte, cur int) int {
	band := m.forwardFanoutLegs(legs, cur)
	if len(band) == 0 {
		return -1
	}
	inBand := func(idx int) bool {
		return slices.Contains(band, idx)
	}
	// Ask the scheduler first, within the band. Plain round-robin splits unequal RTT legs by
	// bandwidth-delay product, making the slower leg the bottleneck.
	if idx := m.tpSelector.SelectForPayload(payload); idx >= 0 && idx < len(legs) && inBand(idx) &&
		!m.legProbeExhausted(idx) && !m.tpSelector.Saturated(idx) {
		return idx
	}
	for _, idx := range band {
		if !m.tpSelector.Saturated(idx) {
			return idx
		}
	}
	return -1
}

// forwardFanoutRoom reports whether the band has send room. It is a pure query with no
// charge or cursor advance, since the parked writer polls it.
func (m *routeMux) forwardFanoutRoom(legs []groupLeg, cur int) bool {
	for _, idx := range m.forwardFanoutLegs(legs, cur) {
		if !m.tpSelector.Saturated(idx) {
			return true
		}
	}
	return false
}

// selectByDirection picks a leg of the wanted class, preferring active ready, active, ready
// standby, then any (#4311, #4319). ok is false only with no leg of that class.
func (m *routeMux) selectByDirection(legs []groupLeg, wantDirect bool, dst, src cipher.PubKey) (*transport.ManagedTransport, routing.Rule, int, bool) {
	n := len(legs)
	if n == 0 {
		return nil, nil, -1, false
	}
	// Base gate: a live, ruled leg whose CLASS (direct vs multihop) matches this
	// end's send direction. The tiers below layer readiness/standby on top.
	classOK := func(idx int) bool {
		tp := legs[idx].tp
		return tp != nil && !tp.Closed() &&
			legIsDirect(tp, dst, src) == wantDirect
	}
	start := int(m.tpIndex.Add(1) - 1)
	scan := func(match func(idx int) bool) (*transport.ManagedTransport, routing.Rule, int, bool) {
		for i := range n {
			idx := ((start % n) + i) % n
			if idx < 0 {
				idx += n
			}
			if match(idx) {
				return legs[idx].tp, legs[idx].fwd, idx, true
			}
		}
		return nil, nil, -1, false
	}

	// Tier 1 is active ready class legs, scheduler's pick first, limited by probe budget so a
	// much slower leg cannot take every other download frame.
	activeReady := func(idx int) bool { return classOK(idx) && m.legReadyAt(idx) }
	withBudget := func(idx int) bool { return activeReady(idx) && !m.legProbeExhausted(idx) }
	if m.tpSelector != nil && m.tpSelector.Len() > 0 {
		if idx := m.tpSelector.Select(); idx >= 0 && idx < n && withBudget(idx) {
			return legs[idx].tp, legs[idx].fwd, idx, true
		}
	}
	if tp, rule, idx, ok := scan(withBudget); ok {
		return tp, rule, idx, true
	}
	// When every active leg is out of probe budget the download must still go somewhere, so
	// the budget is only advisory below.
	if tp, rule, idx, ok := scan(activeReady); ok {
		return tp, rule, idx, true
	}
	// Tier 2: active class leg, ignoring the readiness gate — the mirrored-active
	// reverse leg the exit must send bulk on even though it never received inbound.
	if tp, rule, idx, ok := scan(func(idx int) bool { return classOK(idx) && !m.isLegStandby(idx) }); ok {
		return tp, rule, idx, true
	}
	// Tier 3: ready standby class leg (warm-reserve failover; ignore standby flag).
	if tp, rule, idx, ok := scan(func(idx int) bool { return classOK(idx) && m.legSelectableIgnoringStandby(idx) }); ok {
		return tp, rule, idx, true
	}
	// Tier 4: any class leg at all (ignore both standby and readiness) — never the
	// wrong-direction direct leg while a reverse leg exists.
	if tp, rule, idx, ok := scan(classOK); ok {
		return tp, rule, idx, true
	}
	return nil, nil, -1, false
}
