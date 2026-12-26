// Package router pkg/router/rack_tlp.go c2-net-routing
package router

import (
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// RACK-TLP (RFC 8985) for the mux. A tail-loss probe recovers a lost tail, and DSACK widens
// the reorder window so reordered frames are not retransmitted.

// DSACK reorder-factor adaptation bounds (milli-units: factor ×1000). The
// baseline is rack.reorder_factor itself — see (*routeMux).rackFactorMin.
const (
	rackFactorMaxDefault     = 3000 // cap the widening at 3.0× maxLegRTT
	rackDSACKGrowStepDefault = 250  // widen per DSACK (a spurious retransmit observed)
	rackDecayStepDefault     = 25   // narrow per clean SACK, back toward baseline
)

// Tail-Loss Probe timing bounds.
const (
	tlpPTOFactorDefault     = 2.0                    // PTO ≈ this × slowest active-leg RTT (RFC 8985)
	tlpMinPTODefault        = 100 * time.Millisecond // never probe sooner than this (anti-spurious)
	tlpMaxPTODefault        = 2 * time.Second        // never wait longer than this before probing
	tlpMaxProbesDefault     = 2                      // consecutive probes per stall before deferring to other recovery
	tlpCheckIntervalDefault = 100 * time.Millisecond // service-loop cadence (idle check; sends only when a probe is due)
)

// rackFactor returns the DSACK-adapted multiplier of slow-leg RTT used by rackThreshold.
// It falls back to the static baseline if never set.
func (m *routeMux) rackFactor() float64 {
	v := m.rackFactorMilli.Load()
	if v <= 0 {
		return m.knRatio(routersettings.RackReorderFactor)
	}
	return float64(v) / 1000
}

// growRackFactor widens the reorder factor after a DSACK, up to rackFactorMax.
// It is safe for concurrent use.
func (m *routeMux) growRackFactor(dsackSeq uint32) {
	for {
		cur := m.rackFactorMilli.Load()
		next := cur + int64(m.knInt(routersettings.RackDSACKGrowStep))
		if next > m.rackFactorMax() {
			next = m.rackFactorMax()
		}
		if next == cur {
			return
		}
		if m.rackFactorMilli.CompareAndSwap(cur, next) {
			if m.logger != nil {
				m.logger.Debugf("RACK: DSACK seq=%d (spurious retransmit) → reorder factor widened to %.2f×", dsackSeq, float64(next)/1000)
			}
			return
		}
	}
}

// decayRackFactor moves the reorder factor one step toward the baseline on a clean SACK.
// It is safe for concurrent use.
func (m *routeMux) decayRackFactor() {
	for {
		cur := m.rackFactorMilli.Load()
		if cur <= m.rackFactorMin() {
			return
		}
		next := cur - int64(m.knInt(routersettings.RackDecayStep))
		if next < m.rackFactorMin() {
			next = m.rackFactorMin()
		}
		if m.rackFactorMilli.CompareAndSwap(cur, next) {
			return
		}
	}
}

// onSACKReceived handles a SACK on the sender side and returns sequences to retransmit.
// It also resets the TLP probe budget on progress and adapts the reorder factor.
func (m *routeMux) onSACKReceived(lastContig uint32, words []uint64, dsackSeq uint32, dsack bool) []uint32 {
	if !m.sackEnabled || m.retxBuf == nil {
		return nil
	}
	// Ack progress: the contiguous frontier moved, so the tail is advancing —
	// clear the probe budget so a later stall is treated as a fresh event.
	if prev := m.lastAckedContig.Load(); lastContig > prev {
		m.lastAckedContig.Store(lastContig)
		m.tlpProbeCount.Store(0)
	} else if m.retxBuf.Get(0) != nil { // the first SACK, possibly of sequence 0 alone
		m.tlpProbeCount.Store(0)
	}
	if dsack {
		// A DSACK gives the true delay of a retransmitted frame, which Karn's rule otherwise drops.
		// Without it a spurious-retransmit storm starves the estimate and sustains itself.
		if sentAt, tpID, ok := m.retxBuf.SentInfo(dsackSeq); ok {
			d := time.Since(sentAt)
			m.recordAckDelay(d)
			if tpID != uuid.Nil {
				m.recordAckDelayTp(tpID, d)
			}
		}
		m.growRackFactor(dsackSeq)
	} else {
		m.decayRackFactor()
	}
	th := m.rackThreshold() // computed BEFORE the buffer lock: the per-leg callback must not read the leg table under it
	retx, deferred := m.retxBuf.ProcessSACKWith(lastContig, words, th, func(tpID uuid.UUID) time.Duration { return m.rackThresholdForWith(th, tpID) })
	if deferred > 0 {
		m.retxDeferredYoung.Add(uint64(deferred))
	}
	m.signalWindow() // purged entries may have freed per-leg window for a parked writer
	return retx
}

// ptoInterval is the idle time with unacked data before a tail-loss probe. It follows the
// slowest active leg's RTT, with a floor and cap.
func (m *routeMux) ptoInterval() time.Duration {
	maxRtt := m.maxActiveLegRTTms()
	if maxRtt <= 0 {
		return m.knDur(routersettings.RackDefaultNoRTT) * 2 // no RTT measured yet: conservative
	}
	pto := time.Duration(maxRtt*m.knRatio(routersettings.TLPPTOFactor)) * time.Millisecond
	if pto < m.knDur(routersettings.TLPMinPTO) {
		pto = m.knDur(routersettings.TLPMinPTO)
	}
	if pto > m.knDur(routersettings.TLPMaxPTO) {
		pto = m.knDur(routersettings.TLPMaxPTO)
	}
	return pto
}

// tlpStartBackoffShiftMax caps the wait between probes of sequence 0 at 32 PTOs.
const tlpStartBackoffShiftMax = 5

// tlpProbeSeq returns the tail sequence to probe, or false if none is due. It counts the
// probe as a side effect, and onSACKReceived resets the count.
func (m *routeMux) tlpProbeSeq(now time.Time) (uint32, bool) {
	if !m.sackEnabled || m.retxBuf == nil {
		return 0, false
	}
	tail, ok := m.retxBuf.MaxSeq()
	if !ok {
		return 0, false // nothing outstanding — no tail to probe
	}
	wait, probes := m.ptoInterval(), m.tlpProbeCount.Load()
	if m.retxBuf.Get(0) != nil {
		// The peer sends no SACK before it has sequence 0, so only this probe
		// can repair its loss. It repeats without a budget, more slowly each time.
		tail = 0
		wait <<= min(probes, tlpStartBackoffShiftMax)
	} else if int(probes) >= m.knInt(routersettings.TLPMaxProbes) {
		return 0, false // budget spent; defer to reactive SACK / retx aging
	}
	last := m.lastSendNano.Load()
	if last == 0 {
		return 0, false // nothing sent yet
	}
	if now.Sub(time.Unix(0, last)) < wait {
		return 0, false // not idle long enough
	}
	m.tlpProbeCount.Add(1)
	return tail, true
}

// rackFactorMin is the DSACK adaptation's baseline in milli-units: the live
// rack.reorder_factor, which the widening never narrows back below.
func (m *routeMux) rackFactorMin() int64 {
	return int64(m.knRatio(routersettings.RackReorderFactor) * 1000)
}

// rackFactorMax is the ceiling on the DSACK-driven widening, in milli-units.
func (m *routeMux) rackFactorMax() int64 {
	return int64(m.knRatio(routersettings.RackFactorMax) * 1000)
}
