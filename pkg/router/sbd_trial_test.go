// Package router pkg/router/sbd_trial_test.go c2-net-routing
//
// Tests that a shared-bottleneck park is judged by goodput.
package router

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/transport"
)

// sbdTrialRig is a two-leg group that parks leg 1 at once, with a 1 ns trial window.
func sbdTrialRig(t *testing.T) (*RouteGroup, []uuid.UUID) {
	t.Helper()
	rg, mts, _ := createMuxRouteGroup(t, 2)
	rg.muxEvents = &muxEventRing{}
	sbdDemoteOn(t) // the trial is the arbitration of a PARK, so demotion is on

	rg.legLivenessMu.Lock()
	for _, mt := range mts {
		w := newSBDWindow()
		for _, s := range []float64{50, 62, 50, 62, 50, 62, 50, 62} {
			w.push(s)
		}
		rg.legOWD[mt.Entry.ID] = w
		rg.legE2ELatency[mt.Entry.ID] = 50
	}
	rg.legLivenessMu.Unlock()

	prev := SBDTrialWindow()
	require.True(t, SetSBDTrialWindow(time.Nanosecond))
	t.Cleanup(func() { SetSBDTrialWindow(prev) })

	return rg, []uuid.UUID{mts[0].Entry.ID, mts[1].Entry.ID}
}

// deltas builds one data-progress tick's per-leg recv deltas.
func deltas(ids []uuid.UUID, vals ...uint64) map[uuid.UUID]uint64 {
	out := make(map[uuid.UUID]uint64, len(ids))
	for i, id := range ids {
		if i < len(vals) {
			out[id] = vals[i]
		}
	}
	return out
}

// sbdDemoteOn enables demotion for one test, since it is off by default (sbdDemoteDefault).
func sbdDemoteOn(t *testing.T) {
	t.Helper()
	prev := SBDDemote()
	require.True(t, SetSBDDemote(true))
	t.Cleanup(func() { SetSBDDemote(prev) })
}

// creditSendPath makes leg i appear to have had vals[i] bytes SACK-acked this tick, as
// sbdSendDeltas reads.
func creditSendPath(rg *RouteGroup, ids []uuid.UUID, vals ...uint64) {
	rb := rg.mux.retxBuf
	if rb == nil {
		return
	}
	cur := make(map[uuid.UUID]uint64, len(ids))
	rb.mu.Lock()
	for i, id := range ids {
		if i < len(vals) {
			rb.ackedByTp[id] += vals[i]
		}
		cur[id] = rb.ackedByTp[id]
	}
	rb.mu.Unlock()

	rg.sbdTrialMu.Lock()
	defer rg.sbdTrialMu.Unlock()
	if rg.sbdAckedPrev == nil {
		rg.sbdAckedPrev = make(map[uuid.UUID]uint64, len(ids))
	}
	for i, id := range ids {
		v := uint64(0)
		if i < len(vals) {
			v = vals[i]
		}
		rg.sbdAckedPrev[id] = cur[id] - v
	}
}

// ripenSBDTrials back-dates open trials, since coarse Windows clocks leave a 1 ns window
// never ripe.
func ripenSBDTrials(rg *RouteGroup) {
	rg.sbdTrialMu.Lock()
	defer rg.sbdTrialMu.Unlock()
	for id, tr := range rg.sbdTrials {
		tr.at = tr.at.Add(-time.Hour)
		rg.sbdTrials[id] = tr
	}
}

// sbdTick runs one data-progress tick carrying vals[i] bytes on leg i, on both
// the send path (the evidence) and the recv deltas (the reverse-direction floor).
func sbdTick(rg *RouteGroup, ids []uuid.UUID, vals ...uint64) {
	ripenSBDTrials(rg)
	creditSendPath(rg, ids, vals...)
	rg.enforceBottleneckGroups(deltas(ids, vals...))
}

// TestSBDParkTrialUndoneWhenGoodputDrops checks a park that costs goodput is undone and the
// pair exempted.
func TestSBDParkTrialUndoneWhenGoodputDrops(t *testing.T) {
	rg, ids := sbdTrialRig(t)

	// Tick 1: 9.30 MB/s aggregate across both legs → the detector parks leg 1 and
	// records that rate as the bar its trial must clear.
	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.True(t, rg.mux.isLegStandby(1), "the co-bottlenecked leg is parked (on trial)")
	require.Equal(t, 1, countEvents(rg, MuxEventLegParked))

	// Tick 2: with leg 1 out the group delivers 6.80 MB/s — a 27% fall, far past
	// the 15% limit, so the park cost real capacity.
	sbdTick(rg, ids, 34_000_000, 0)

	require.False(t, rg.mux.isLegStandby(1), "a park that cost the group goodput must be undone")
	require.Equal(t, 1, countEvents(rg, MuxEventParkTrialFailed), "the failed trial is visible as a mux event")
	require.Equal(t, 1, countEvents(rg, MuxEventLegPromoted), "the unpark is countable against the park")
	require.True(t, rg.sbdSuppressed(ids[0], ids[1]), "the pair is marked verified-independent")
	require.Equal(t, 1, countEvents(rg, MuxEventLegParked), "and the same tick must not re-park it")

	// The backoff doubles on a repeat and never merges the pair while it runs.
	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.False(t, rg.mux.isLegStandby(1), "the suppressed pair stays two pipes for the backoff window")
	require.Equal(t, 2*sbdBackoffDefault, rg.noteSBDIndependent(ids[0], ids[1]), "a repeat failure doubles the exemption")
}

// TestSBDParkStandsWhenGoodputHolds checks a park that costs nothing stays.
func TestSBDParkStandsWhenGoodputHolds(t *testing.T) {
	rg, ids := sbdTrialRig(t)

	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.True(t, rg.mux.isLegStandby(1))

	// The remaining leg picks up what the parked one was carrying: 9.30 → 9.18
	// MB/s, a 1% dip well inside the limit.
	sbdTick(rg, ids, 45_900_000, 0)

	require.True(t, rg.mux.isLegStandby(1), "a park that cost no goodput stands")
	require.Zero(t, countEvents(rg, MuxEventParkTrialFailed))
	require.Zero(t, countEvents(rg, MuxEventLegPromoted))
	require.False(t, rg.sbdSuppressed(ids[0], ids[1]), "an upheld park proves nothing about independence")

	// An idle group is no evidence either way: a park that lands while nothing is
	// moving can never fail its trial.
	require.False(t, sbdTrialFailed(0, 0, SBDTrialLoss()), "an idle trial cannot fail")
}

// TestSBDTrialKnobs checks the trial settings are live, default to the constants and refuse
// meaningless values.
func TestSBDTrialKnobs(t *testing.T) {
	require.Equal(t, sbdTrialWindowDefault, SBDTrialWindow())
	require.Equal(t, sbdTrialLossDefault, SBDTrialLoss())
	require.Equal(t, sbdBackoffDefault, SBDBackoff())

	pw, pl, pb := SBDTrialWindow(), SBDTrialLoss(), SBDBackoff()
	t.Cleanup(func() { SetSBDTrialWindow(pw); SetSBDTrialLoss(pl); SetSBDBackoff(pb) })

	require.True(t, SetSBDTrialWindow(7*time.Second))
	require.Equal(t, 7*time.Second, SBDTrialWindow())
	require.True(t, SetSBDTrialLoss(0.4))
	require.Equal(t, 0.4, SBDTrialLoss())
	require.False(t, sbdTrialFailed(100, 70, SBDTrialLoss()), "a 30% fall is inside a 40% limit")
	require.True(t, SetSBDBackoff(time.Minute))
	require.Equal(t, time.Minute, SBDBackoff())
	require.Equal(t, time.Minute, nextSBDBackoff(0), "the first exemption is the knob's value")
	require.Equal(t, sbdBackoffMax, nextSBDBackoff(sbdBackoffMax), "the doubling is capped")

	require.False(t, SetSBDTrialWindow(0), "non-positive is refused")
	require.False(t, SetSBDTrialLoss(0), "a zero loss limit would undo every park on noise")
	require.False(t, SetSBDTrialLoss(1), "a limit of 1 could never be reached")
	require.False(t, SetSBDBackoff(-time.Second), "non-positive is refused")
}

// TestSBDNoParkWithoutTrafficToRuleOn checks an idle group is not parked, since that trial
// could never fail.
func TestSBDNoParkWithoutTrafficToRuleOn(t *testing.T) {
	rg, ids := sbdTrialRig(t)

	// An idle tick: the legs co-vary (they always do when neither is loaded) but
	// nothing is moving, so there is no bottleneck to have detected.
	sbdTick(rg, ids, 0, 0)
	require.False(t, rg.mux.isLegStandby(1), "a park may not be decided on an idle group")
	require.Zero(t, countEvents(rg, MuxEventLegParked))

	// A DOWNLOAD's worth of received bytes is not evidence either: the delay
	// samples come from the send path, and at this end that path is idle.
	rg.enforceBottleneckGroups(deltas(ids, 25_000_000, 21_500_000))
	require.False(t, rg.mux.isLegStandby(1), "recv-side traffic is the opposite end of the samples")
	require.Zero(t, countEvents(rg, MuxEventLegParked))

	// A trickle below the floor is no better: 64 KiB/s is the bar, and a tick
	// carrying half of it over legDataProgressIntervalDefault does not clear it.
	sbdTick(rg, ids, uint64(sbdMinEvidenceRateDefault*legDataProgressIntervalDefault/time.Second)/2, 0)
	require.False(t, rg.mux.isLegStandby(1), "a trickle below the evidence floor is not evidence")
	require.Zero(t, countEvents(rg, MuxEventLegParked))

	// Loaded, the very same grouping parks the redundant leg as before — the floor
	// gates when the detector may rule, not what it rules.
	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.True(t, rg.mux.isLegStandby(1), "a loaded group is still ruled on")
	require.Equal(t, 1, countEvents(rg, MuxEventLegParked))
}

// TestSBDRefutedParkIsRememberedAfterMirroredPromote checks suppression is recorded even if
// already promoted.
func TestSBDRefutedParkIsRememberedAfterMirroredPromote(t *testing.T) {
	rg, ids := sbdTrialRig(t)

	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.True(t, rg.mux.isLegStandby(1), "precondition: the co-bottlenecked leg is parked on trial")

	// The peer's mirrored leg-state promote lands before the trial is read.
	rg.mux.setLegStandby(1, false)

	// The trial is now ripe and the goodput fell by 27%: the ruling is refuted.
	sbdTick(rg, ids, 34_000_000, 0)

	require.Equal(t, 1, countEvents(rg, MuxEventParkTrialFailed), "the refutation is recorded even with nothing to unpark")
	require.Zero(t, countEvents(rg, MuxEventLegPromoted), "a leg already active needs no unpark")
	require.True(t, rg.sbdSuppressed(ids[0], ids[1]), "the pair must be marked verified-independent")
	require.False(t, rg.mux.isLegStandby(1), "and the same tick must not re-park it")

	// The backoff holds across further loaded ticks — this is what stops the
	// immediate re-park the live run showed five seconds after the first.
	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.False(t, rg.mux.isLegStandby(1), "the suppressed pair stays two pipes for the backoff window")
	require.Equal(t, 1, countEvents(rg, MuxEventLegParked), "no re-park inside the backoff")
}

// TestSBDTrialHasNoVerdictOnAnIdleTick checks a trial stays open below the evidence floor.
func TestSBDTrialHasNoVerdictOnAnIdleTick(t *testing.T) {
	rg, ids := sbdTrialRig(t)

	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.True(t, rg.mux.isLegStandby(1), "precondition: the co-bottlenecked leg is parked on trial")

	// Three ticks between bench rows: nothing is moving, so nothing is decided.
	for range 3 {
		sbdTick(rg, ids, 10, 0)
	}
	require.True(t, rg.mux.isLegStandby(1), "an idle tick may not end a trial either way")
	require.Zero(t, countEvents(rg, MuxEventParkTrialFailed), "2 B/s is not a refutation")
	rg.sbdTrialMu.Lock()
	_, open := rg.sbdTrials[ids[1]]
	rg.sbdTrialMu.Unlock()
	require.True(t, open, "the trial must stay open, not end on no evidence")

	// The next loaded tick is the real A/B, and here the park cost 27%.
	sbdTick(rg, ids, 34_000_000, 0)
	require.False(t, rg.mux.isLegStandby(1), "a park refuted under load is undone")
	require.Equal(t, 1, countEvents(rg, MuxEventParkTrialFailed))
}

// sbdCorrelatedRig is a two-leg group whose legs carry the same delay signature
// (so the detector rules on them) with demotion left at its default.
func sbdCorrelatedRig(t *testing.T) (*RouteGroup, []*transport.ManagedTransport, []uuid.UUID) {
	t.Helper()
	rg, mts, _ := createMuxRouteGroup(t, 2)
	rg.muxEvents = &muxEventRing{}
	require.False(t, SBDDemote(), "demotion must be off unless a test asks for it")

	rg.legLivenessMu.Lock()
	for _, mt := range mts {
		w := newSBDWindow()
		for _, s := range []float64{50, 62, 50, 62, 50, 62, 50, 62} {
			w.push(s)
		}
		rg.legOWD[mt.Entry.ID] = w
		rg.legE2ELatency[mt.Entry.ID] = 50
	}
	rg.legLivenessMu.Unlock()
	return rg, mts, []uuid.UUID{mts[0].Entry.ID, mts[1].Entry.ID}
}

// sbdLegWeights rebuilds capacity weights over equal-byte legs, so only grouping affects
// them.
func sbdLegWeights(rg *RouteGroup, mts []*transport.ManagedTransport) []float64 {
	rg.mux.tpSelector.SetMode(WeightModeCapacity)
	for i := range mts {
		rg.mux.recordSent(i, 1000)
	}
	rg.mux.rebuildWeights(tpLegs(mts))
	return append([]float64(nil), rg.mux.tpSelector.capacityWeights...)
}

// TestSBDRulingIsRecordedNotActedOnByDefault checks that with sbd_demote off a ruling only
// logs sbd_ruling.
func TestSBDRulingIsRecordedNotActedOnByDefault(t *testing.T) {
	rg, _, ids := sbdCorrelatedRig(t)

	sbdTick(rg, ids, 25_000_000, 21_500_000)

	require.False(t, rg.mux.isLegStandby(1), "a ruling must not park a leg with demotion off")
	require.Zero(t, countEvents(rg, MuxEventLegParked), "and must not emit a park event")
	require.Equal(t, 1, countEvents(rg, MuxEventSBDRuling), "the ruling itself is recorded")

	var reason string
	for _, e := range rg.muxEvents.snapshot() {
		if e.Event == MuxEventSBDRuling {
			reason = e.Reason
		}
	}
	require.Contains(t, reason, "leg 1", "the ruling names the leg it would have parked")
	require.Contains(t, reason, "skew", "and the correlation numbers behind it")
	require.Contains(t, reason, "B/s", "and the rate it was read at")

	// Nothing stands as a trial either: there is no park to arbitrate.
	rg.sbdTrialMu.Lock()
	n := len(rg.sbdTrials)
	rg.sbdTrialMu.Unlock()
	require.Zero(t, n, "a ruling that parked nothing opens no trial")
}

// TestSBDRulingWithDemoteOffTouchesNoWeights checks demote off keeps every leg's send
// weight.
func TestSBDRulingWithDemoteOffTouchesNoWeights(t *testing.T) {
	rg, mts, ids := sbdCorrelatedRig(t)

	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.Equal(t, 1, countEvents(rg, MuxEventSBDRuling), "precondition: the detector did rule")

	require.Empty(t, rg.mux.legGroupIDs(), "no grouping may reach the mux while demotion is off")

	w := sbdLegWeights(rg, mts)
	require.Len(t, w, 2)
	require.InDelta(t, 1000, w[0], 1e-9, "leg 0 keeps its own throughput")
	require.InDelta(t, 1000, w[1], 1e-9, "the leg the ruling named keeps its send weight — this is the defect")
}

// TestSBDRulingIsRateLimitedPerPair checks one ruling per pair per SBDBackoff window.
func TestSBDRulingIsRateLimitedPerPair(t *testing.T) {
	rg, _, ids := sbdCorrelatedRig(t)

	for range 10 {
		sbdTick(rg, ids, 25_000_000, 21_500_000)
	}
	require.Equal(t, 1, countEvents(rg, MuxEventSBDRuling), "ten ticks on one pair are one diagnosis")

	// Past the window the pair is reported again — the record is rate limited, not
	// one-shot.
	prev := SBDBackoff()
	require.True(t, SetSBDBackoff(time.Nanosecond))
	t.Cleanup(func() { SetSBDBackoff(prev) })
	// Past one tick of the clock: Windows can return the same time for two
	// reads milliseconds apart, and an unchanged time is inside any window.
	time.Sleep(20 * time.Millisecond)
	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.Equal(t, 2, countEvents(rg, MuxEventSBDRuling), "a new backoff window records the pair again")
}

// TestSBDNoRulingOrGroupingBelowTheEvidenceFloor checks an idle tick gives no ruling,
// grouping or event.
func TestSBDNoRulingOrGroupingBelowTheEvidenceFloor(t *testing.T) {
	rg, mts, ids := sbdCorrelatedRig(t)

	// 6 B/s on the send path: the rate the live misruling was read at.
	sbdTick(rg, ids, 30, 0)

	require.Zero(t, countEvents(rg, MuxEventSBDRuling), "an idle tick is not evidence of a shared queue")
	require.Empty(t, rg.mux.legGroupIDs(), "and no grouping is computed from it")

	w := sbdLegWeights(rg, mts)
	require.InDelta(t, 1000, w[0], 1e-9)
	require.InDelta(t, 1000, w[1], 1e-9, "weights are untouched below the floor")
}

// TestSBDGroupingReachesTheMuxWhenDemotionIsOn checks a shared pair counts as one capacity
// unit.
func TestSBDGroupingReachesTheMuxWhenDemotionIsOn(t *testing.T) {
	rg, mts, ids := sbdCorrelatedRig(t)
	sbdDemoteOn(t)

	sbdTick(rg, ids, 25_000_000, 21_500_000)
	require.True(t, rg.mux.isLegStandby(1), "precondition: with demotion on the redundant leg is parked")

	rg.mux.legMu.Lock()
	g0, g1 := rg.mux.groupOf(0), rg.mux.groupOf(1)
	rg.mux.legMu.Unlock()
	require.Equal(t, g0, g1, "the two legs are grouped as one bottleneck")

	w := sbdLegWeights(rg, mts)
	require.InDelta(t, 1000, w[0], 1e-9, "the representative carries the group's aggregate")
	require.InDelta(t, 0, w[1], 1e-9, "and the parked member carries nothing")
}

// TestSBDDemoteKnob: the gate is a live route setting, off by default, and it
// round-trips both ways.
func TestSBDDemoteKnob(t *testing.T) {
	require.Equal(t, sbdDemoteDefault, SBDDemote())
	require.False(t, SBDDemote(), "the measured default is OFF")

	prev := SBDDemote()
	t.Cleanup(func() { SetSBDDemote(prev) })

	require.True(t, SetSBDDemote(true))
	require.True(t, SBDDemote())
	require.True(t, SetSBDDemote(false), "unlike the numeric knobs there is no value to refuse")
	require.False(t, SBDDemote())
}

// TestSBDMinEvidenceRateKnob checks the floor is a live setting and zero is refused.
func TestSBDMinEvidenceRateKnob(t *testing.T) {
	require.Equal(t, int64(sbdMinEvidenceRateDefault), SBDMinEvidenceRate())
	require.Equal(t, int64(64<<10), SBDMinEvidenceRate(), "the documented default is 64 KiB/s")

	prev := SBDMinEvidenceRate()
	t.Cleanup(func() { SetSBDMinEvidenceRate(prev) })

	require.True(t, SetSBDMinEvidenceRate(1<<20))
	require.Equal(t, int64(1<<20), SBDMinEvidenceRate())
	require.False(t, SetSBDMinEvidenceRate(0), "a floor of zero is what made an idle park permanent")
	require.False(t, SetSBDMinEvidenceRate(-1), "non-positive is refused")
	require.Equal(t, int64(1<<20), SBDMinEvidenceRate(), "a refused value must not be installed")
}
