// Package router pkg/router/route_mux_window.go c2-net-routing
package router

import (
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/transport"
)

// rebuildWeights updates transport selection weights based on current latency.
func (m *routeMux) rebuildWeights(legs []groupLeg) {
	if m.tpSelector == nil {
		return
	}
	// Capacity mode weights legs by bytes moved since the last rebuild, so weights follow recent
	// throughput, not lifetime totals.
	if m.tpSelector.Mode() == WeightModeCapacity {
		m.legMu.Lock()
		// Per-leg recent throughput (bytes moved since the last rebuild).
		deltas := make([]float64, len(m.legs))
		active := make([]bool, len(m.legs))
		for i, lc := range m.legs {
			if lc == nil {
				continue
			}
			total := lc.sentBytes.Load() + lc.recvBytes.Load()
			delta := total - lc.lastTotalBytes
			lc.lastTotalBytes = total
			deltas[i] = float64(delta)
			// Standby legs get zero weight, or a frame on one stalls the reorder frontier. Bytes are
			// still sampled so a promotion starts fresh.
			active[i] = !lc.standby
		}
		// Count shared-bottleneck legs as one pipe (RFC 8382). One representative gets the group's
		// total and the rest zero, so it is not over-subscribed.
		rep := make(map[int]int, len(m.legs)) // group id -> representative leg index
		groupSum := make(map[int]float64, len(m.legs))
		for i, lc := range m.legs {
			if lc == nil || !active[i] {
				continue
			}
			g := m.groupOf(i)
			groupSum[g] += deltas[i]
			cur, ok := rep[g]
			if !ok || deltas[i] > deltas[cur] {
				rep[g] = i
			}
		}
		weights := make([]float64, len(m.legs))
		var maxW float64
		for g, r := range rep {
			weights[r] = groupSum[g]
			if weights[r] > maxW {
				maxW = weights[r]
			}
		}
		// Give each group's representative a floor share so a fresh leg can measure goodput and
		// ramp. Skip when all idle.
		if maxW > 0 {
			floor := maxW * capacityColdFloorFrac
			for _, r := range rep {
				if weights[r] < floor {
					weights[r] = floor
				}
			}
		}
		m.legMu.Unlock()
		m.tpSelector.SetCapacityWeights(weights)
	}
	// Build the per-leg ECF snapshot, with end-to-end RTT. OTIAS and STMS use the same state and
	// differ only in the per-frame pick.
	if m.tpSelector.Mode().isPredictive() || (m.sackEnabled && m.retxBuf != nil) {
		m.refreshLegWindows(legs)
	}
	m.tpSelector.Rebuild(legs)
}

// refreshLegWindows updates each leg's RTT, delivery rate and send window for the selector.
// Run from rebuildWeights and every windowRefreshInterval.
func (m *routeMux) refreshLegWindows(legs []groupLeg) {
	if m.tpSelector == nil {
		return
	}
	// Read acked bytes before taking legMu. The SACK handler holds the retx lock while reading
	// the leg table, so the other order deadlocks.
	ackedByIdx := make([]uint64, len(legs))
	if m.retxBuf != nil {
		for i := range legs {
			tp := legs[i].tp
			if tp != nil {
				ackedByIdx[i] = m.retxBuf.AckedBytes(tp.Entry.ID)
			}
		}
	}
	// Read each leg's send-to-ack delay once, outside legMu, for both the RTT basis and window.
	adByIdx := make([]float64, len(legs))
	for i := range legs {
		tp := legs[i].tp
		if tp != nil {
			adByIdx[i] = m.ackDelayMsTp(tp.Entry.ID)
		}
	}
	{
		m.legMu.Lock()
		now := time.Now().UnixNano()
		var elapsed float64
		if m.ecfLastRebuildNano != 0 {
			elapsed = float64(now-m.ecfLastRebuildNano) / float64(time.Second)
		}
		states := make([]ecfLegState, len(m.legs))
		for i, lc := range m.legs {
			if lc == nil {
				continue
			}
			// Send rate over the refresh window (bytes/sec).
			sent := lc.sentBytes.Load()
			var rate float64
			if elapsed > 0 {
				rate = float64(byteDelta(sent, lc.ecfLastSentBytes)) / elapsed
			}
			lc.ecfLastSentBytes = sent
			// RTT and jitter use max(first-hop RTT, send-to-ack delay). First-hop alone stalls ECF
			// spill and makes RACK declare in-flight frames lost.
			var rttMs, hopMs float64
			if i < len(legs) && legs[i].tp != nil {
				hopMs = legs[i].tp.GetLatency()
				rttMs = hopMs
				if ad := adByIdx[i]; ad > rttMs {
					rttMs = ad
				}
			}
			// Track the first-hop minimum separately. It caps the BDP baseline.
			if hopMs > 0 {
				switch {
				case lc.ecfHopRttMinMs == 0 || hopMs < lc.ecfHopRttMinMs:
					lc.ecfHopRttMinMs = hopMs
				default:
					lc.ecfHopRttMinMs += routersettings.EcfRttMinCreep.Ratio() * (hopMs - lc.ecfHopRttMinMs)
				}
			}
			if rttMs > 0 {
				if lc.ecfRttMs == 0 {
					lc.ecfRttMs = rttMs
					lc.ecfRttMinMs = rttMs
				} else {
					dev := rttMs - lc.ecfRttMs
					if dev < 0 {
						dev = -dev
					}
					lc.ecfJitterMs = routersettings.EcfJitterAlpha.Ratio()*dev + (1-routersettings.EcfJitterAlpha.Ratio())*lc.ecfJitterMs
					lc.ecfRttMs = routersettings.EcfRttAlpha.Ratio()*rttMs + (1-routersettings.EcfRttAlpha.Ratio())*lc.ecfRttMs
					// Baseline is the running minimum of the end-to-end value with slow creep, matching what
					// ecfSaturated compares against.
					if rttMs < lc.ecfRttMinMs {
						lc.ecfRttMinMs = rttMs
					} else {
						lc.ecfRttMinMs += routersettings.EcfRttMinCreep.Ratio() * (lc.ecfRttMs - lc.ecfRttMinMs)
					}
				}
			}
			// Use the first-hop minimum for BDP, never live RTT. Our own window cannot inflate it, while
			// combined delay ratchets up across transfers.
			bdpRttMs := lc.ecfHopRttMinMs
			if bdpRttMs <= 0 {
				bdpRttMs = lc.ecfRttMinMs
			}
			if bdpRttMs <= 0 {
				bdpRttMs = lc.ecfRttMs
			}
			// The window follows SACK-proven delivery per baseline RTT, not send rate, which counts
			// queued bytes as capacity. Cold legs keep the send-rate BDP.
			cwnd := rate * bdpRttMs / 1000.0
			if m.retxBuf != nil && i < len(legs) && legs[i].tp != nil {
				acked := ackedByIdx[i]
				switch {
				case acked == 0:
					// cold: nothing acknowledged yet, send-rate BDP + probe budget
				case lc.ecfLastAckedBytes == 0:
					lc.ecfLastAckedBytes = acked
					lc.ecfLastAckedNano = now
				default:
					// Change the window only on new acks. Otherwise keep it, not the send-rate estimate.
					delta := byteDelta(acked, lc.ecfLastAckedBytes)
					if dt := float64(now-lc.ecfLastAckedNano) / float64(time.Second); delta > 0 && dt > 0 {
						deliv := float64(delta) / dt
						// Size the window over the feedback delay, which only widens it and expires with
						// ackDelayStale. A shorter RTT starved the window under load.
						fbMs := bdpRttMs
						if ad := adByIdx[i]; ad > fbMs {
							fbMs = ad
						}
						cwnd = deliv * fbMs / 1000.0 * EcfWindowMargin()
						lc.ecfCwndBytes = cwnd
						lc.ecfLastAckedBytes = acked
						lc.ecfLastAckedNano = now
						lc.ecfDelivBps = foldDeliv(lc.ecfDelivBps, deliv)
					} else if lc.ecfCwndBytes > 0 {
						cwnd = lc.ecfCwndBytes
					}
					// After a second of silence fold zero into the delivery EWMA. The window changes only on
					// ack evidence.
					if now-lc.ecfLastAckedNano > int64(time.Second) {
						lc.ecfDelivBps = foldDeliv(lc.ecfDelivBps, 0)
					}
				}
			}
			// Clamp every path, or a cold or just-promoted leg gets an unbounded window.
			if lo := float64(EcfMinWindowBytes()); cwnd < lo {
				cwnd = lo
			}
			if hi := float64(EcfMaxWindowBytes()); cwnd > hi {
				cwnd = hi
			}
			ready := lc.ready && !lc.standby
			states[i] = ecfLegState{
				rttMs:      lc.ecfRttMs,
				rttMinMs:   lc.ecfRttMinMs,
				jitterMs:   lc.ecfJitterMs,
				rateBps:    rate,
				cwndBytes:  cwnd,
				ready:      ready,
				delivBps:   lc.ecfDelivBps,
				delivKnown: lc.ecfLastAckedNano != 0,
			}
		}
		rulings := m.ruleProbeOnlyLegsLocked(states)
		m.ecfLastRebuildNano = now
		m.legMu.Unlock()
		m.tpSelector.SetECFState(states)
		m.reportProbeRulings(legs, rulings)
	}
}

// legProbeRuling is a leg entering or leaving probe-only, reported with legMu dropped.
type legProbeRuling struct {
	idx       int
	probeOnly bool
	reason    string
}

// ruleProbeOnlyLegsLocked caps a leg to probes only if it fails both delay and goodput by
// LegStarveRatio against the best. Cold legs are never ruled. Caller holds legMu.
func (m *routeMux) ruleProbeOnlyLegsLocked(states []ecfLegState) []legProbeRuling {
	ratio := LegStarveRatio()
	best, bestDeliv := 0.0, 0.0
	for i := range states {
		if !states[i].ready {
			continue
		}
		if states[i].rttMs > 0 && (best == 0 || states[i].rttMs < best) {
			best = states[i].rttMs
		}
		if states[i].delivKnown && states[i].delivBps > bestDeliv {
			bestDeliv = states[i].delivBps
		}
	}
	var out []legProbeRuling
	for i, lc := range m.legs {
		if lc == nil || i >= len(states) {
			continue
		}
		basis, deliv := states[i].rttMs, states[i].delivBps
		outclassedByDelay := basis >= m.knRatio(routersettings.LegProbeMinBasisMs) && basis > ratio*best
		unproductive := states[i].delivKnown && bestDeliv > 0 && deliv*ratio < bestDeliv
		probeOnly := ratio > 1 && best > 0 && states[i].ready &&
			outclassedByDelay && unproductive
		was := math.Float64frombits(lc.probeBasisBits.Load()) > 0
		switch {
		case probeOnly:
			lc.probeBasisBits.Store(math.Float64bits(basis))
		default:
			lc.probeBasisBits.Store(0)
		}
		if probeOnly == was {
			continue
		}
		r := legProbeRuling{idx: i, probeOnly: probeOnly}
		if probeOnly {
			r.reason = fmt.Sprintf("delay basis %.0f ms against the best active leg's %.0f ms (more than %.1fx) AND delivering %.0f B/s against its %.0f B/s (under 1/%.1f) — capped at %d bytes per %.0f ms window instead of a proportional share; not parked, the probe keeps measuring it",
				basis, best, ratio, deliv, bestDeliv, ratio, LegProbeBytes(), m.probeWindowMs(basis))
		} else {
			why := fmt.Sprintf("delay basis %.0f ms is back within %.1fx of the best active leg's %.0f ms", basis, ratio, best)
			if outclassedByDelay {
				why = fmt.Sprintf("delivering %.0f B/s against the best active leg's %.0f B/s — slow but productive", deliv, bestDeliv)
			}
			r.reason = why + " — full share restored"
		}
		out = append(out, r)
	}
	return out
}

// reportProbeRulings records probe-only changes as mux events. Call with legMu dropped.
func (m *routeMux) reportProbeRulings(legs []groupLeg, rulings []legProbeRuling) {
	if len(rulings) == 0 || m.onLegProbeRuling == nil {
		return
	}
	for _, r := range rulings {
		var tp *transport.ManagedTransport
		if r.idx < len(legs) {
			tp = legs[r.idx].tp
		}
		m.onLegProbeRuling(r.idx, len(legs), tp, r.probeOnly, r.reason)
	}
}

// SetLegProbeRulingFn wires the callback for probe-only and restore events.
func (m *routeMux) SetLegProbeRulingFn(fn func(idx, legs int, tp *transport.ManagedTransport, probeOnly bool, reason string)) {
	m.onLegProbeRuling = fn
}

// foldDeliv smooths delivery-rate samples, since one short refresh can make a productive leg
// look idle and get starved.
func foldDeliv(prev, sample float64) float64 {
	if prev <= 0 {
		return sample
	}
	a := LegDelivAlpha()
	return a*sample + (1-a)*prev
}

// probeWindowMs is one probe budget's duration, the leg's basis floored at
// legProbeMinWindow.
func (m *routeMux) probeWindowMs(basisMs float64) float64 {
	if lo := float64(m.knDur(routersettings.LegProbeMinWindow)) / float64(time.Millisecond); basisMs < lo {
		return lo
	}
	return basisMs
}

// legProbeExhausted reports a probe-only leg over budget, skipped while another can take the
// frame. The window rolls here, paced by the leg's basis.
func (m *routeMux) legProbeExhausted(idx int) bool {
	if idx < 0 {
		return false
	}
	m.legMu.RLock()
	defer m.legMu.RUnlock()
	if idx >= len(m.legs) || m.legs[idx] == nil {
		return false
	}
	lc := m.legs[idx]
	basis := math.Float64frombits(lc.probeBasisBits.Load())
	if basis <= 0 {
		return false
	}
	now := time.Now().UnixNano()
	win := int64(m.probeWindowMs(basis) * float64(time.Millisecond))
	start := lc.probeWinNano.Load()
	if now-start >= win && lc.probeWinNano.CompareAndSwap(start, now) {
		lc.probeWinBytes.Store(0)
	}
	return lc.probeWinBytes.Load() >= uint64(LegProbeBytes()) //nolint:gosec // LegProbeBytes is refused unless positive
}

// firstProbeReadyLeg returns the first live ready leg with probe budget, or -1.
func (m *routeMux) firstProbeReadyLeg(legs []groupLeg) int {
	for idx := range legs {
		tp := legs[idx].tp
		if tp == nil || tp.Closed() || !m.legReadyAt(idx) {
			continue
		}
		if !m.legProbeExhausted(idx) {
			return idx
		}
	}
	return -1
}

// feedInflight gives the selector each leg's real unacked bytes, so saturation reflects
// true backlog.
func (m *routeMux) feedInflight(legs []groupLeg) {
	if m.retxBuf == nil || !m.sackEnabled || m.tpSelector == nil {
		return
	}
	ids := make([]uuid.UUID, len(legs))
	for i := range legs {
		tp := legs[i].tp
		if tp != nil {
			ids[i] = tp.Entry.ID
		}
	}
	m.tpSelector.SetInflight(m.retxBuf.HeldBytes(ids))
}

// signalWindow wakes a writer in waitSendWindow, coalescing wake-ups.
func (m *routeMux) signalWindow() {
	if m.windowCh == nil {
		return
	}
	select {
	case m.windowCh <- struct{}{}:
	default:
	}
}

// sendWindowBlocked checks only the confined leg (plus fan-out siblings) for forward, else
// all ready legs. Runs without rg.mu, using the atomic mirror.
func (m *routeMux) sendWindowBlocked(legs []groupLeg) bool {
	if !ForwardSpill() {
		if idx := m.confinedForwardIdx(); idx >= 0 && m.forwardSender() {
			if m.forwardFanoutActive() {
				return !m.forwardFanoutRoom(legs, idx)
			}
			return m.tpSelector.Saturated(idx)
		}
	}
	return m.tpSelector.AllReadySaturated()
}

// waitSendWindow parks a writer until window frees, the group closes or sendWindowWaitMax.
// No-op without SACK and a predictive scheduler.
func (m *routeMux) waitSendWindow(legs []groupLeg, closed <-chan struct{}) {
	if m.retxBuf == nil || !m.sackEnabled || m.tpSelector == nil {
		return
	}
	deadline := time.Now().Add(SendWindowWaitMax())
	waited := false
	for {
		m.feedInflight(legs)
		// This loop alone sees writer demand with fresh in-flight, so fan-out engages here.
		m.noteForwardLoad(legs)
		if !m.sendWindowBlocked(legs) {
			return
		}
		if !waited {
			m.sendWindowWaits.Add(1)
			waited = true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			m.sendWindowTimeouts.Add(1)
			return
		}
		if remaining > m.knDur(routersettings.SendWindowPoll) {
			remaining = m.knDur(routersettings.SendWindowPoll)
		}
		t := time.NewTimer(remaining)
		select {
		case <-m.windowCh:
		case <-t.C:
		case <-closed:
			t.Stop()
			return
		}
		t.Stop()
	}
}
