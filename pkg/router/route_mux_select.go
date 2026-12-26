// Package router pkg/router/route_mux_select.go c2-net-routing
package router

import (
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// selectTransport picks a leg (payload may be nil) and applies the best-effort FEC block
// cap, inert without FEC. Caller holds the RouteGroup mu.
func (m *routeMux) selectTransport(legs []groupLeg, payload []byte) (*transport.ManagedTransport, routing.Rule, int, error) {
	tp, rule, idx, err := m.selectTransportRaw(legs, payload)
	if err != nil || idx < 0 {
		return tp, rule, idx, err
	}
	if alt, ok := m.fecStripeReassign(legs, idx); ok && alt < len(legs) {
		tp, rule, idx = legs[alt].tp, legs[alt].fwd, alt
	}
	m.fecStripeUse(idx)
	return tp, rule, idx, nil
}

func (m *routeMux) selectTransportRaw(legs []groupLeg, payload []byte) (*transport.ManagedTransport, routing.Rule, int, error) {
	if len(legs) == 0 {
		return nil, nil, -1, ErrNoTransports
	}

	// With CapUniDir, use the mirrored active legs of the wanted class. ok=false only with no
	// reverse leg, so downloads never hit the direct leg or spray standbys.
	if directional, wantDirect, dstPK, srcPK := m.dirConfig(); directional {
		// The forward direction rides one leg, decided by our role, not the flip controller's class
		// mapping, or a flipped upload gets split across multihop legs.
		if m.forwardSender() {
			if tp, rule, idx, ok := m.selectConfinedForwardFor(legs, payload, wantDirect, dstPK, srcPK); ok {
				return tp, rule, idx, nil
			}
		} else if tp, rule, idx, ok := m.selectByDirection(legs, wantDirect, dstPK, srcPK); ok {
			// REVERSE (exit -> client: downloads) keeps its fan-out untouched.
			return tp, rule, idx, nil
		}
		// Reverse with no class leg falls through to the standard path. Forward never gets here,
		// since selectConfinedForward widens its own candidates.
	}

	// Payload-inspecting modes pick by the bytes. An empty payload uses the schedule.
	if m.tpSelector != nil && len(payload) > 0 {
		switch m.tpSelector.Mode() {
		case WeightModeSizeThreshold,
			WeightModeSticky5Tuple,
			WeightModeLatencyAdaptive,
			WeightModeDSCPPriority,
			WeightModeECF,
			WeightModeOTIAS,
			WeightModeSTMS:
			m.feedInflight(legs)
			idx := m.tpSelector.SelectForPayload(payload)
			// A probe-only leg over budget declines here and the weighted path re-homes the frame.
			if idx < len(legs) && !m.legProbeExhausted(idx) {
				tp := legs[idx].tp
				if tp != nil && !tp.Closed() && m.legReadyAt(idx) {
					return tp, legs[idx].fwd, idx, nil
				}
			}
		}
	}

	// Use weighted selector if available
	if m.tpSelector != nil && m.tpSelector.Len() > 0 {
		idx := m.tpSelector.Select()
		// A weighted pick on a full-window leg moves to one with room, so windows bound every mode.
		if m.retxBuf != nil && m.sackEnabled {
			m.feedInflight(legs)
			if m.tpSelector.Saturated(idx) {
				if alt := m.tpSelector.FirstUnsaturated(); alt >= 0 {
					idx = alt
				}
			}
		}
		// A pick on a leg out of probe budget moves to one with a share left.
		if m.legProbeExhausted(idx) {
			if alt := m.firstProbeReadyLeg(legs); alt >= 0 {
				idx = alt
			}
		}
		if idx < len(legs) {
			tp := legs[idx].tp
			if tp != nil && !tp.Closed() && m.legReadyAt(idx) {
				return tp, legs[idx].fwd, idx, nil
			}
		}
	}

	// Round-robin skipping dead, unready and wrong-direction legs. Leg 0 is always ready.
	n := uint32(len(legs)) //nolint:gosec
	start := m.tpIndex.Add(1) - 1
	for i := range n {
		idx := int((start + i) % n) //nolint:gosec
		tp := legs[idx].tp
		if tp != nil && !tp.Closed() && m.legReadyAt(idx) {
			return tp, legs[idx].fwd, idx, nil
		}
	}

	// Emergency failover: with no active leg selectable, use any live ready standby so the
	// connection survives. Never an unconfirmed leg.
	for i := range n {
		idx := int((start + i) % n) //nolint:gosec
		tp := legs[idx].tp
		if tp != nil && !tp.Closed() && m.legSelectableIgnoringStandby(idx) {
			return tp, legs[idx].fwd, idx, nil
		}
	}
	return nil, nil, -1, ErrNoSuitableTransport
}

// selectFastestTransport picks the lowest-latency ready active leg for retransmits, any
// mode, to heal the gap fast. With no measurements it takes the first.
func (m *routeMux) selectFastestTransport(legs []groupLeg) (*transport.ManagedTransport, routing.Rule, int, error) {
	if len(legs) == 0 {
		return nil, nil, -1, ErrNoTransports
	}
	bestIdx, firstReady := -1, -1
	bestLat := -1.0
	for idx := range legs {
		tp := legs[idx].tp
		if tp == nil || tp.Closed() || !m.legReadyAt(idx) {
			continue
		}
		if firstReady < 0 {
			firstReady = idx
		}
		lat := tp.GetLatency()
		if lat <= 0 {
			continue // unknown latency — only a last resort
		}
		if bestLat < 0 || lat < bestLat {
			bestLat, bestIdx = lat, idx
		}
	}
	if bestIdx < 0 {
		bestIdx = firstReady
	}
	if bestIdx < 0 {
		return nil, nil, -1, ErrNoSuitableTransport
	}
	return legs[bestIdx].tp, legs[bestIdx].fwd, bestIdx, nil
}

// selectRetxTransport is selectFastestTransport but avoids the last send's leg, which may
// be a black hole. With no other ready leg it allows it (skycoin/skywire#5113).
func (m *routeMux) selectRetxTransport(legs []groupLeg, avoid uuid.UUID) (*transport.ManagedTransport, routing.Rule, int, error) {
	if avoid == uuid.Nil || len(legs) < 2 {
		return m.selectFastestTransport(legs)
	}
	if idx := m.retxLegAvoiding(legs, []uuid.UUID{avoid}); idx >= 0 {
		return legs[idx].tp, legs[idx].fwd, idx, nil
	}
	// Nothing else is ready: better to retry down the same leg than to
	// drop the frame the receiver's frontier is waiting for.
	return m.selectFastestTransport(legs)
}

// retxLegAvoiding is the lowest-latency ready leg whose transport is not in
// avoid, or -1 when there is none. A leg of unknown latency is a last resort.
func (m *routeMux) retxLegAvoiding(legs []groupLeg, avoid []uuid.UUID) int {
	bestIdx, firstReady := -1, -1
	bestLat := -1.0
	for idx := range legs {
		tp := legs[idx].tp
		if tp == nil || tp.Closed() || slices.Contains(avoid, tp.Entry.ID) || !m.legReadyAt(idx) {
			continue
		}
		if firstReady < 0 {
			firstReady = idx
		}
		lat := tp.GetLatency()
		if lat <= 0 {
			continue
		}
		if bestLat < 0 || lat < bestLat {
			bestLat, bestIdx = lat, idx
		}
	}
	if bestIdx < 0 {
		return firstReady
	}
	return bestIdx
}

// retxLastTp is the transport a held sequence was last sent on, or uuid.Nil when
// the buffer no longer holds it. Feeds selectRetxTransport.
func (m *routeMux) retxLastTp(seq uint32) uuid.UUID {
	if m.retxBuf == nil {
		return uuid.Nil
	}
	_, tpID, ok := m.retxBuf.SentInfo(seq)
	if !ok {
		return uuid.Nil
	}
	return tpID
}

// SetLegLatencyFn wires the end-to-end latency lookup in ms (0 = unmeasured). Without it,
// first-hop RTT is used.
func (m *routeMux) SetLegLatencyFn(fn func(uuid.UUID) float64) { m.legLatencyFn = fn }

// forwardSender reports whether this end is the initiator, which always sends forward. The
// flip controller changes leg class, not who the client is.
func (m *routeMux) forwardSender() bool {
	m.legMu.RLock()
	defer m.legMu.RUnlock()
	return m.directional && m.initiator
}

// SetForwardRehomeFn wires the callback for forward leg moves, run under the route group's
// mu.
func (m *routeMux) SetForwardRehomeFn(fn func(prev, next int, tp *transport.ManagedTransport, legs int, reason string)) {
	m.onForwardRehome = fn
}

// SetForwardFanoutFn wires the callback for forward fan-out under load and its end.
// Called once.
func (m *routeMux) SetForwardFanoutFn(fn func(on bool, idx int, reason string)) {
	m.onForwardFanout = fn
}

// confinedForwardIdx returns the confined forward leg or -1. Lock-free for readers without
// rg.mu.
func (m *routeMux) confinedForwardIdx() int { return int(m.confinedFwdCur.Load()) }

// selectConfinedForward sends every forward frame on one leg. Unless --forward-spill, a full
// window makes the writer wait, not split across skewed legs. payload is nil on retx.
func (m *routeMux) selectConfinedForward(legs []groupLeg,
	wantDirect bool, dst, src cipher.PubKey) (*transport.ManagedTransport, routing.Rule, int, bool) {
	return m.selectConfinedForwardFor(legs, nil, wantDirect, dst, src)
}

// selectConfinedForwardFor is selectConfinedForward with the frame in hand.
func (m *routeMux) selectConfinedForwardFor(legs []groupLeg, payload []byte,
	wantDirect bool, dst, src cipher.PubKey) (*transport.ManagedTransport, routing.Rule, int, bool) {
	idx := m.confinedForwardLeg(legs, wantDirect, dst, src)
	if idx < 0 || idx >= len(legs) {
		return nil, nil, -1, false
	}
	// Under sustained load, frames go to a band leg with room, else the confined leg. Re-read
	// in-flight per frame, or the stride collapses onto the confined leg.
	if m.tpSelector != nil && m.retxBuf != nil && m.sackEnabled && m.forwardFanoutActive() {
		m.feedInflight(legs)
		if alt := m.pickFanoutLeg(legs, payload, idx); alt >= 0 && alt < len(legs) {
			return legs[alt].tp, legs[alt].fwd, alt, true
		}
	}
	if ForwardSpill() && m.tpSelector != nil && m.retxBuf != nil && m.sackEnabled {
		m.feedInflight(legs)
		if m.tpSelector.Saturated(idx) {
			if alt := m.tpSelector.FirstUnsaturated(); alt >= 0 && alt < len(legs) {
				if tp := legs[alt].tp; tp != nil && !tp.Closed() && m.legReadyAt(alt) {
					return tp, legs[alt].fwd, alt, true
				}
			}
		}
	}
	return legs[idx].tp, legs[idx].fwd, idx, true
}

// forwardCandidates widens in three passes: wanted class and active, then any active, then
// any live leg with a rule, so a parked group still sends.
func (m *routeMux) forwardCandidates(legs []groupLeg, wantDirect bool, dst, src cipher.PubKey) []int {
	live := func(idx int) bool {
		tp := legs[idx].tp
		return tp != nil && !tp.Closed()
	}
	for _, match := range []func(int) bool{
		func(idx int) bool {
			return live(idx) && legIsDirect(legs[idx].tp, dst, src) == wantDirect && m.legReadyAt(idx)
		},
		func(idx int) bool { return live(idx) && m.legReadyAt(idx) },
		func(idx int) bool { return live(idx) && m.legSelectableIgnoringStandby(idx) },
	} {
		cand := make([]int, 0, len(legs))
		for idx := range legs {
			if match(idx) {
				cand = append(cand, idx)
			}
		}
		if len(cand) > 0 {
			return cand
		}
	}
	return nil
}

// forwardLatencies uses end-to-end latency only if all candidates have it, else first-hop
// for all, never mixed. ok=false keeps the lowest index.
func (m *routeMux) forwardLatencies(legs []groupLeg, cand []int) ([]float64, bool) {
	lat := make([]float64, len(cand))
	if m.legLatencyFn != nil {
		ok := true
		for i, idx := range cand {
			ms := m.legLatencyFn(legs[idx].tp.Entry.ID)
			if ms <= 0 {
				ok = false
				break
			}
			lat[i] = ms
		}
		if ok {
			return lat, true
		}
	}
	for i, idx := range cand {
		ms := legs[idx].tp.GetLatency()
		if ms <= 0 {
			return nil, false
		}
		lat[i] = ms
	}
	return lat, true
}

// confinedForwardLeg picks the lowest-latency leg, cached and with hysteresis. Dead or
// parked incumbents drop at once as a rehome. Caller holds rg.mu.
func (m *routeMux) confinedForwardLeg(legs []groupLeg, wantDirect bool, dst, src cipher.PubKey) int {
	now := time.Now().UnixNano()
	if m.confinedFwdIdx >= 0 && m.confinedFwdIdx < len(legs) &&
		now-m.confinedFwdAtNano < int64(confinedForwardRefresh) {
		if tp := legs[m.confinedFwdIdx].tp; tp != nil && !tp.Closed() && m.legReadyAt(m.confinedFwdIdx) {
			return m.confinedFwdIdx
		}
	}

	cand := m.forwardCandidates(legs, wantDirect, dst, src)
	if len(cand) == 0 {
		return -1
	}
	lat, measured := m.forwardLatencies(legs, cand)

	prev := m.confinedFwdIdx
	// Is the leg the direction already holds still eligible?
	held := -1
	for i, idx := range cand {
		if idx == prev {
			held = i
			break
		}
	}

	best, bestAt := cand[0], 0
	if measured {
		for i := range cand {
			if lat[i] < lat[bestAt] {
				best, bestAt = cand[i], i
			}
		}
	} else if held >= 0 {
		// Not comparably measured: never move a direction that is already placed.
		best, bestAt = prev, held
	}

	// A leg held before any measurement is a placeholder, replaced without hysteresis or rehome.
	placeholder := held >= 0 && m.confinedFwdLatMs <= 0

	reason := ""
	switch {
	case placeholder:
		m.confinedFwdChalIdx, m.confinedFwdChalHits = -1, 0
	case held < 0 && prev >= 0:
		reason = fmt.Sprintf("leg %d is no longer selectable (dead, parked to standby, or a direct leg joined) — rehomed to leg %d", prev, best)
	case held >= 0 && best != prev && measured:
		// Hysteresis: the challenger must clear the margin on consecutive samples.
		margin := ForwardSwitchMargin()
		if lat[bestAt] > lat[held]*(1-margin) {
			m.confinedFwdChalIdx, m.confinedFwdChalHits = -1, 0
			best, bestAt = prev, held
			break
		}
		if m.confinedFwdChalIdx == best {
			m.confinedFwdChalHits++
		} else {
			m.confinedFwdChalIdx, m.confinedFwdChalHits = best, 1
		}
		if m.confinedFwdChalHits < m.knInt(routersettings.ForwardSwitchSamples) {
			best, bestAt = prev, held
			break
		}
		reason = fmt.Sprintf("leg %d measured %.0f ms against leg %d's %.0f ms (at least %.0f%% lower for %d consecutive samples)",
			best, lat[bestAt], prev, lat[held], margin*100, m.knInt(routersettings.ForwardSwitchSamples))
		m.confinedFwdChalIdx, m.confinedFwdChalHits = -1, 0
	default:
		m.confinedFwdChalIdx, m.confinedFwdChalHits = -1, 0
	}

	at := now
	if measured {
		m.confinedFwdLatMs = lat[bestAt]
	} else {
		// Nothing was measured, so re-measure on the next frame instead of holding the placeholder.
		m.confinedFwdLatMs, at = 0, 0
	}
	m.confinedFwdIdx, m.confinedFwdAtNano = best, at
	m.confinedFwdCur.Store(int64(best))
	if reason != "" && prev != best && m.onForwardRehome != nil {
		m.onForwardRehome(prev, best, legs[best].tp, len(legs), reason)
	}
	return best
}
