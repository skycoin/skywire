// Package router pkg/router/hol_retx.go c2-net-routing
package router

import (
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// Proactive head-of-line retransmit (CapHOLRetx). A frontier gap older than about a fast-leg
// RTT is resent on the fastest leg, using the SACK as is and never skipping it.

const (
	// holRetxGapFloor is the minimum gap age before a proactive retransmit, since younger gaps
	// are ordinary interleave.
	holRetxGapFloorDefault = 4 * time.Millisecond
	// holRetxRTTFactor scales the fastest live leg's RTT into the gap-age threshold.
	holRetxRTTFactorDefault = 1.0
	// holRetxMaxFill bounds the missing seqs one nudge resends, so a SACK cannot cause a large
	// burst.
	holRetxMaxFillDefault = 4
	// holRetxPerSeqFloor is the minimum re-nudge interval per seq, to avoid a storm on tiny-RTT
	// legs.
	holRetxPerSeqFloorDefault = 4 * time.Millisecond
)

// holGapThreshold returns max(floor, RTT*factor). A non-positive RTT uses the floor.
func (m *routeMux) holGapThreshold(fastestRTTms float64) time.Duration {
	if fastestRTTms <= 0 {
		return m.knDur(routersettings.HolRetxGapFloor)
	}
	d := time.Duration(fastestRTTms*m.knRatio(routersettings.HolRetxRTTFactor)) * time.Millisecond
	if d < m.knDur(routersettings.HolRetxGapFloor) {
		return m.knDur(routersettings.HolRetxGapFloor)
	}
	return d
}

// holPerSeqInterval is the minimum spacing for resending the same seq, max(floor, RTT).
func (m *routeMux) holPerSeqInterval(fastestRTTms float64) time.Duration {
	if fastestRTTms <= 0 {
		return m.knDur(routersettings.HolRetxPerSeqFloor)
	}
	d := time.Duration(fastestRTTms) * time.Millisecond
	if d < m.knDur(routersettings.HolRetxPerSeqFloor) {
		return m.knDur(routersettings.HolRetxPerSeqFloor)
	}
	return d
}

// frontierMissingSeqs returns up to max contiguous missing seqs from lastContiguous+1. An
// empty bitmap returns nil. Word w bit i is seq lastContiguous+1+w*64+i.
func frontierMissingSeqs(lastContiguous uint32, words []uint64, max int) []uint32 {
	if len(words) == 0 || max <= 0 {
		return nil
	}
	var out []uint32
	for w, word := range words {
		for i := range uint32(64) {
			if word&(1<<i) != 0 {
				return out // first received seq ends the contiguous frontier run
			}
			seq := lastContiguous + 1 + uint32(w)*64 + i
			out = append(out, seq)
			if len(out) >= max {
				return out
			}
		}
	}
	return out
}

// holRetxTracker rate limits proactive retransmits per seq. It is needed because that path
// bypasses retxMinAge and could otherwise storm.
type holRetxTracker struct {
	mu       sync.Mutex
	lastNano map[uint32]int64
}

func newHolRetxTracker() *holRetxTracker {
	return &holRetxTracker{lastNano: make(map[uint32]int64)}
}

// Due reports whether seq may be resent at now given interval, and records now if so.
func (t *holRetxTracker) Due(seq uint32, interval time.Duration, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	nowNano := now.UnixNano()
	if prev, ok := t.lastNano[seq]; ok && nowNano-prev < int64(interval) {
		return false
	}
	t.lastNano[seq] = nowNano
	return true
}

// Purge drops seqs at or below belowSeq, so the map stays bounded.
func (t *holRetxTracker) Purge(belowSeq uint32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for seq := range t.lastNano {
		if seq <= belowSeq {
			delete(t.lastNano, seq)
		}
	}
}

// fastestLegLatency returns the lowest RTT (ms) of live non-standby legs, or 0 if
// unmeasured. Caller holds rg.mu.
func (m *routeMux) fastestLegLatency(legs []groupLeg) float64 {
	best := 0.0
	for idx := range legs {
		tp := legs[idx].tp
		if tp == nil || tp.Closed() || !m.legReadyAt(idx) {
			continue
		}
		lat := tp.GetLatency()
		if lat <= 0 {
			continue
		}
		if best == 0 || lat < best {
			best = lat
		}
	}
	return best
}

// legLatencyByTp returns each live leg's RTT (ms), standby included, as max(first hop, end
// to end). The first hop alone resends frames still in flight. Caller holds rg.mu.
func (m *routeMux) legLatencyByTp(legs []groupLeg) map[uuid.UUID]float64 {
	out := make(map[uuid.UUID]float64, len(legs))
	for _, lg := range legs {
		tp := lg.tp
		if tp == nil || tp.Closed() {
			continue
		}
		lat := tp.GetLatency()
		if e2e := m.legE2ERttMsTp(tp.Entry.ID); e2e > lat {
			lat = e2e
		}
		if lat > 0 {
			out[tp.Entry.ID] = lat
		}
	}
	return out
}

// proactiveRetxSeqs returns the held frontier seqs to resend now, rate limited per seq. It
// returns nil without CapHOLRetx.
func (m *routeMux) proactiveRetxSeqs(lastContiguous uint32, words []uint64, fastestRTTms float64, legRTTms map[uuid.UUID]float64, now time.Time) []uint32 {
	if !m.holRetxEnabled || m.retxBuf == nil || m.holRetx == nil {
		return nil
	}
	m.holRetx.Purge(lastContiguous)
	cand := frontierMissingSeqs(lastContiguous, words, m.knInt(routersettings.HolRetxMaxFill))
	if len(cand) == 0 {
		return nil
	}
	interval := m.holPerSeqInterval(fastestRTTms)
	fallbackTh := m.holGapThreshold(fastestRTTms)
	// Floor every gate at the measured send-to-ack delay, since a younger hole is queued rather
	// than lost.
	ackTh := time.Duration(m.ackDelayMs()) * time.Millisecond
	var due []uint32
	for _, seq := range cand {
		// Only retransmit seqs we still hold: a seq already purged from the retx
		// buffer was acknowledged, so it is not the one blocking the frontier.
		sentAt, tpID, held := m.retxBuf.SentInfo(seq)
		if !held {
			continue
		}
		// Judge a seq against its own leg's RTT times the RACK margin, or slow-leg frames get
		// duplicated. The fastest-leg value is only for unknown legs.
		gapTh := fallbackTh
		if rtt, ok := legRTTms[tpID]; ok && rtt > 0 {
			gapTh = m.holGapThreshold(rtt * m.knRatio(routersettings.RackReorderFactor))
		}
		// The leg's own delay basis also floors the gate, times the reorder margin since the basis
		// is a mean (see rackThresholdForWith).
		legAckTh := ackTh
		if basis := m.legDelayBasisMs(tpID); basis > 0 {
			if own := time.Duration(basis*m.rackFactor()) * time.Millisecond; own > legAckTh {
				legAckTh = own
			}
		}
		if legAckTh > gapTh {
			gapTh = legAckTh
		}
		if now.Sub(sentAt) < gapTh {
			// Young on its own leg. Counted when the fastest-leg fallback would
			// have nudged it, so retx_deferred_young covers both request paths.
			if gapTh > fallbackTh && now.Sub(sentAt) >= fallbackTh {
				m.retxDeferredYoung.Add(1)
			}
			continue
		}
		if m.holRetx.Due(seq, interval, now) {
			due = append(due, seq)
		}
	}
	return due
}
