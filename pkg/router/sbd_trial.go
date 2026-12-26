// Package router pkg/router/sbd_trial.go c2-net-routing
//
// A shared-bottleneck park is a trial. This holds pending trials, pair suppression and
// unpark (math in bottleneck.go).
package router

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/transport"
)

// sbdTrial is one standing park trial, with the keeper leg and the pre-park goodput (B/s)
// to beat.
type sbdTrial struct {
	keeper   uuid.UUID
	at       time.Time
	baseRate float64
}

// sbdSuppression is how long a verified-independent pair may not be merged. The span
// doubles on each failure.
type sbdSuppression struct {
	until time.Time
	span  time.Duration
}

// beginSBDTrial records a park trial. A leg already on trial keeps its first baseRate, or
// the trial could never fail.
func (rg *RouteGroup) beginSBDTrial(parked, keeper uuid.UUID, baseRate float64) {
	if parked == uuid.Nil {
		return
	}
	rg.sbdTrialMu.Lock()
	defer rg.sbdTrialMu.Unlock()
	if rg.sbdTrials == nil {
		rg.sbdTrials = make(map[uuid.UUID]sbdTrial)
	}
	if _, running := rg.sbdTrials[parked]; running {
		return
	}
	rg.sbdTrials[parked] = sbdTrial{keeper: keeper, at: time.Now(), baseRate: baseRate}
}

// sbdSendDeltas returns each leg's SACK-acked bytes since the last call, the send side like
// the delay samples.
func (rg *RouteGroup) sbdSendDeltas(tps []*transport.ManagedTransport) map[uuid.UUID]uint64 {
	out := make(map[uuid.UUID]uint64, len(tps))
	if rg.mux == nil || rg.mux.retxBuf == nil {
		return out
	}
	cur := make(map[uuid.UUID]uint64, len(tps))
	for _, tp := range tps {
		if tp == nil {
			continue
		}
		cur[tp.Entry.ID] = rg.mux.retxBuf.AckedBytes(tp.Entry.ID)
	}
	rg.sbdTrialMu.Lock()
	defer rg.sbdTrialMu.Unlock()
	if rg.sbdAckedPrev == nil {
		rg.sbdAckedPrev = make(map[uuid.UUID]uint64, len(tps))
	}
	for id, c := range cur {
		prev, seen := rg.sbdAckedPrev[id]
		rg.sbdAckedPrev[id] = c
		if seen && c > prev {
			out[id] = c - prev
		}
	}
	return out
}

// sbdSuppressed reports whether a failed trial already proved these two legs
// independent and the pair's window is still open.
func (rg *RouteGroup) sbdSuppressed(a, b uuid.UUID) bool {
	if a == uuid.Nil || b == uuid.Nil {
		return false
	}
	rg.sbdTrialMu.Lock()
	defer rg.sbdTrialMu.Unlock()
	s, ok := rg.sbdIndependent[sbdPair(a, b)]
	return ok && time.Now().Before(s.until)
}

// sbdLegID returns leg i's transport ID, or uuid.Nil when the index is out of
// range or the leg is gone. Pure.
func sbdLegID(tps []*transport.ManagedTransport, i int) uuid.UUID {
	if i < 0 || i >= len(tps) || tps[i] == nil {
		return uuid.Nil
	}
	return tps[i].Entry.ID
}

// sbdRulingDue limits observation-only rulings to one per pair per SBDBackoff window, and
// stamps the pair.
func (rg *RouteGroup) sbdRulingDue(a, b uuid.UUID) bool {
	if a == uuid.Nil || b == uuid.Nil {
		return true
	}
	key := sbdPair(a, b)
	now := time.Now()
	rg.sbdTrialMu.Lock()
	defer rg.sbdTrialMu.Unlock()
	if rg.sbdRuledAt == nil {
		rg.sbdRuledAt = make(map[sbdPairKey]time.Time)
	}
	if last, ok := rg.sbdRuledAt[key]; ok && now.Sub(last) < SBDBackoff() {
		return false
	}
	rg.sbdRuledAt[key] = now
	return true
}

// noteSBDIndependent exempts a pair whose park failed, doubling the previous span even
// after expiry.
func (rg *RouteGroup) noteSBDIndependent(a, b uuid.UUID) time.Duration {
	key := sbdPair(a, b)
	rg.sbdTrialMu.Lock()
	defer rg.sbdTrialMu.Unlock()
	if rg.sbdIndependent == nil {
		rg.sbdIndependent = make(map[sbdPairKey]sbdSuppression)
	}
	span := nextSBDBackoff(rg.sbdIndependent[key].span)
	rg.sbdIndependent[key] = sbdSuppression{until: time.Now().Add(span), span: span}
	return span
}

// sbdTrialVerdict is one ripe trial's outcome, resolved under the trial lock and
// acted on outside it (the unpark takes the mux and rg locks).
type sbdTrialVerdict struct {
	tpID   uuid.UUID
	keeper uuid.UUID
	leg    int
	base   float64
	failed bool
}

// evaluateSBDTrials unparks legs whose goodput fell over SBDTrialLoss. Idle ticks give no
// verdict. Run before ruling.
func (rg *RouteGroup) evaluateSBDTrials(rate float64, tps []*transport.ManagedTransport) {
	if rg.mux == nil {
		return
	}
	idx := make(map[uuid.UUID]int, len(tps))
	for i, tp := range tps {
		if tp != nil {
			idx[tp.Entry.ID] = i
		}
	}

	now, window, loss := time.Now(), SBDTrialWindow(), SBDTrialLoss()
	floor := float64(SBDMinEvidenceRate())
	var ripe []sbdTrialVerdict
	rg.sbdTrialMu.Lock()
	for id, tr := range rg.sbdTrials {
		i, live := idx[id]
		if !live {
			delete(rg.sbdTrials, id) // the leg was removed; nothing to arbitrate
			continue
		}
		if rate < floor {
			// An idle tick gives no verdict, so the trial stays open.
			continue
		}
		if now.Sub(tr.at) < window {
			continue
		}
		delete(rg.sbdTrials, id)
		ripe = append(ripe, sbdTrialVerdict{tpID: id, keeper: tr.keeper, leg: i, base: tr.baseRate,
			failed: sbdTrialFailed(tr.baseRate, rate, loss)})
	}
	rg.sbdTrialMu.Unlock()
	if len(ripe) == 0 {
		return
	}
	slices.SortFunc(ripe, func(x, y sbdTrialVerdict) int {
		return cmp.Compare(x.leg, y.leg)
	})

	for _, v := range ripe {
		switch {
		case !v.failed:
			rg.logger.Debugf("shared-bottleneck: park of leg %d stands — send-path goodput %.0f→%.0f B/s over the %v trial, no capacity was lost",
				v.leg, v.base, rate, window)
		default:
			// Record suppression first even if the leg is already active, or the next tick re-parks the
			// pair.
			span := rg.noteSBDIndependent(v.tpID, v.keeper)
			dropPct := 0.0
			if v.base > 0 {
				dropPct = (v.base - rate) / v.base * 100
			}
			reason := fmt.Sprintf("shared-bottleneck park trial FAILED: send-path goodput %.0f→%.0f B/s (-%.1f%%, limit %.0f%%) with leg %d parked — the legs carry independent capacity; unparked, pair exempt from SBD for %v",
				v.base, rate, dropPct, loss*100, v.leg, span)
			rg.logger.Infof("%s", reason)
			rg.undoRefutedPark(v, tps, reason,
				"shared-bottleneck park trial failed: aggregate goodput fell, leg re-admitted")
		}
	}
}

// undoRefutedPark logs a refuted park and unparks the leg, bypassing legParkMinHold, and
// mirrors it to the peer.
func (rg *RouteGroup) undoRefutedPark(v sbdTrialVerdict, tps []*transport.ManagedTransport, reason, promoted string) {
	var tp *transport.ManagedTransport
	if v.leg < len(tps) {
		tp = tps[v.leg]
	}
	rg.noteLegEvent(MuxEventParkTrialFailed, reason, MuxByAdaptive, v.leg, len(tps), tp, nil)
	// v.leg is where the leg was when the trial was read. The unpark goes by
	// transport ID, so a prune since then cannot move it onto another leg.
	if standby, ok := rg.legStandbyByID(v.tpID); !ok || !standby {
		return // gone, or something already re-admitted it; nothing to undo
	}
	idx, tp, ok := rg.setLegStandbyByID(v.tpID, false)
	if !ok {
		return
	}
	rg.clearAdaptivePark(v.tpID)
	rg.sendLegStateByID(v.tpID, false)
	rg.noteLegEvent(MuxEventLegPromoted, promoted, MuxByAdaptive, idx, rg.legCount(), tp, nil)
}
