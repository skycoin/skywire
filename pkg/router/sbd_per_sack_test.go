// Package router pkg/router/sbd_per_sack_test.go c2-net-routing
//
// Tests per-SACK shared-bottleneck delay sampling and RACK judging a frame by its own leg's
// delay.
package router

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// sbdSACKRig is a two-leg group feeding per-SACK samples into SBD with the rate limiter
// off.
func sbdSACKRig(t *testing.T) (*RouteGroup, []uuid.UUID) {
	t.Helper()
	rg, mts, _ := createMuxRouteGroup(t, 2)
	rg.muxEvents = &muxEventRing{} // capture the park event the verdict emits
	rg.mux.onLegDelaySample = rg.foldLegDelaySample
	sbdDemoteOn(t) // these cases are about what a ruling DOES
	prev := SBDSampleInterval()
	require.True(t, SetSBDSampleInterval(time.Nanosecond))
	t.Cleanup(func() { SetSBDSampleInterval(prev) })
	return rg, []uuid.UUID{mts[0].Entry.ID, mts[1].Entry.ID}
}

// sbdSACK delivers one delay sample (ms) and clears the fold stamp, since coarse clocks on
// Windows and macOS drop it.
func sbdSACK(rg *RouteGroup, tpID uuid.UUID, ms float64) {
	rg.mux.ackDelayByTpMu.Lock()
	rg.mux.sbdFoldNano = nil
	rg.mux.ackDelayByTpMu.Unlock()
	rg.mux.recordAckDelayTp(tpID, time.Duration(ms*float64(time.Millisecond)))
}

// TestSBDRulesWithinAFewSACKs checks two legs behind one uplink are grouped after a few
// SACKs.
func TestSBDRulesWithinAFewSACKs(t *testing.T) {
	rg, ids := sbdSACKRig(t)

	// Correlated legs with different base delays, since the RFC 8382 statistics are
	// scale-invariant.
	leg0 := []float64{50, 62, 50, 62, 50, 62, 50, 62}
	leg1 := []float64{80, 99, 80, 99, 80, 99, 80, 99}
	sacks := 0
	for i := range leg0 {
		sbdSACK(rg, ids[0], leg0[i])
		sbdSACK(rg, ids[1], leg1[i])
		sacks++
	}
	require.LessOrEqual(t, sacks, sbdWindowSamplesDefault, "a verdict must not need more SACKs than the window holds")

	sbdTick(rg, ids, 5_000_000, 5_000_000)
	require.True(t, rg.mux.isLegStandby(1), "co-bottlenecked leg must be parked from the per-SACK samples alone")
	require.False(t, rg.mux.isLegStandby(0), "the primary is never parked")
	require.Equal(t, 1, countEvents(rg, MuxEventLegParked), "the park must emit the same single leg_parked event")
}

// TestSBDDoesNotParkUncorrelatedLegs checks unrelated delay series are not merged.
func TestSBDDoesNotParkUncorrelatedLegs(t *testing.T) {
	rg, ids := sbdSACKRig(t)

	// Leg 0 oscillates hard (a shared queue); leg 1 is all but flat (its own
	// uncongested pipe): the CV test separates them.
	leg0 := []float64{50, 140, 50, 140, 50, 140, 50, 140}
	leg1 := []float64{90, 90.5, 90, 90.5, 90, 90.5, 90, 90.5}
	for i := range leg0 {
		sbdSACK(rg, ids[0], leg0[i])
		sbdSACK(rg, ids[1], leg1[i])
	}

	sbdTick(rg, ids, 5_000_000, 5_000_000)
	require.False(t, rg.mux.isLegStandby(0))
	require.False(t, rg.mux.isLegStandby(1), "legs with unrelated delay signatures are two pipes, not one")
	require.Zero(t, countEvents(rg, MuxEventLegParked))
}

// TestSBDSampleIntervalRateLimitsFolds checks a SACK burst folds only one sample per leg.
func TestSBDSampleIntervalRateLimitsFolds(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 2)
	rg.mux.onLegDelaySample = rg.foldLegDelaySample
	require.Equal(t, sbdSampleIntervalDefault, SBDSampleInterval(), "default must be the compiled-in constant")

	id := mts[0].Entry.ID
	for range 20 {
		rg.mux.recordAckDelayTp(id, 40*time.Millisecond)
	}
	rg.legLivenessMu.Lock()
	n := len(rg.legOWD[id].samples())
	rg.legLivenessMu.Unlock()
	require.Equal(t, 1, n, "a burst inside one SBDSampleInterval folds exactly one sample")
}

// TestSBDMinSamplesKnob checks raising the live sample floor withholds the verdict.
func TestSBDMinSamplesKnob(t *testing.T) {
	require.Equal(t, sbdMinSamplesDefault, SBDMinSamples())
	prev := SBDMinSamples()
	t.Cleanup(func() { SetSBDMinSamples(prev) })

	corr := computeSBDStats([]float64{50, 62, 50, 62, 50, 62})
	require.True(t, sbdSimilar(corr, corr))
	require.True(t, SetSBDMinSamples(12))
	require.False(t, sbdSimilar(corr, corr), "six samples must not satisfy a floor of twelve")
	require.False(t, SetSBDMinSamples(0), "non-positive is refused")
	require.False(t, SetSBDSampleInterval(0), "non-positive is refused")
}

// TestRackDoesNotJudgeSlowLegByFastLegDelay checks a near first hop does not hide a slow
// route's end-to-end delay.
func TestRackDoesNotJudgeSlowLegByFastLegDelay(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("sbd-test")
	m := newRouteMux(log, true)
	setLegRTTs(m, []float64{151, 151}) // both legs look 151 ms from the near edge
	fast, slow := uuid.New(), uuid.New()
	m.setLegE2ERTT(fast, 151)
	m.setLegE2ERTT(slow, 410) // ...but the slow leg's ROUTE is 410 ms

	group := m.rackThreshold()
	require.InDelta(t, float64(151*1.25*float64(time.Millisecond)), float64(group), float64(time.Millisecond),
		"group-wide threshold is the slowest ecfRttMs × the reorder factor")
	require.GreaterOrEqual(t, m.rackThresholdFor(slow), 512*time.Millisecond,
		"the slow leg's holes must wait for the slow leg's own delay")
	require.Equal(t, group, m.rackThresholdFor(fast), "a leg at the group basis keeps the group threshold")

	// Seq 7 rode the slow leg, seq 8 the fast one, both sent 300 ms ago — past
	// the group threshold (189 ms), well inside the slow leg's own (512 ms).
	for seq, tp := range map[uint32]uuid.UUID{7: slow, 8: fast} {
		m.retxBuf.Store(seq, []byte("f"), tp)
		m.retxBuf.mu.Lock()
		m.retxBuf.entries[seq].sentAt = time.Now().Add(-300 * time.Millisecond)
		m.retxBuf.mu.Unlock()
	}
	got := m.onSACKReceived(6, []uint64{0b100}, 0, false) // bit 2 = seq 9 received; 7 and 8 missing
	require.Equal(t, []uint32{8}, got, "only the fast leg's hole is overdue; the 410 ms leg's frame is in ordinary flight")
}

// TestLegLatencyByTpUsesEndToEnd checks the proactive HoL gate uses the same end-to-end
// basis.
func TestLegLatencyByTpUsesEndToEnd(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 2)
	mts[0].SetLatency(20)
	mts[1].SetLatency(20)
	rg.mux.setLegE2ERTT(mts[1].Entry.ID, 410)

	got := rg.mux.legLatencyByTp(tpLegs(mts))
	require.InDelta(t, 20, got[mts[0].Entry.ID], 0.001, "a leg with no pong sample keeps its first-hop RTT")
	require.InDelta(t, 410, got[mts[1].Entry.ID], 0.001, "a slow-routed leg is judged on its whole route")
}

// legDelaySamples drives one SACK through a retx buffer and returns the per-leg
// delay samples it produced, keyed by transport.
func legDelaySamples(rb *retxBuffer, lastContig uint32, words []uint64) map[uuid.UUID][]float64 {
	got := map[uuid.UUID][]float64{}
	rb.onAckDelayTp = func(tp uuid.UUID, d time.Duration) {
		got[tp] = append(got[tp], float64(d)/float64(time.Millisecond))
	}
	rb.ProcessSACK(lastContig, words, time.Second)
	return got
}

// TestSACKSamplesOnlyNewlyAckedFramesPerLeg checks frames purged behind a stall are not
// per-leg samples.
func TestSACKSamplesOnlyNewlyAckedFramesPerLeg(t *testing.T) {
	rb := newRetxBuffer(64)
	legA, legB := uuid.New(), uuid.New()

	// Six frames striped A,B,A,B,A,B, all sent ~400ms ago behind one stalled
	// frontier; seq 6 (leg B) is the one whose arrival advances it.
	for seq := uint32(1); seq <= 6; seq++ {
		tp := legA
		if seq%2 == 0 {
			tp = legB
		}
		rb.Store(seq, []byte("frame"), tp)
	}
	rb.mu.Lock()
	for seq := uint32(1); seq <= 6; seq++ {
		rb.entries[seq].sentAt = time.Now().Add(-400 * time.Millisecond)
	}
	rb.mu.Unlock()

	got := legDelaySamples(rb, 6, nil)
	require.Empty(t, got[legA], "the frames purged behind the frontier are not this leg's round trips")
	require.Len(t, got[legB], 1, "exactly one sample: the frame that moved the frontier")
	require.InDelta(t, 400, got[legB][0], 50)

	// The bitmap half: seqs the SACK newly reports above the frontier ARE each
	// leg's own round trips, and each carries its own age.
	rb2 := newRetxBuffer(64)
	rb2.Store(10, []byte("frame"), legA)
	rb2.Store(11, []byte("frame"), legB)
	rb2.mu.Lock()
	rb2.entries[10].sentAt = time.Now().Add(-120 * time.Millisecond)
	rb2.entries[11].sentAt = time.Now().Add(-320 * time.Millisecond)
	rb2.mu.Unlock()

	got2 := legDelaySamples(rb2, 9, []uint64{0b11}) // seqs 10 and 11 received
	require.Len(t, got2[legA], 1)
	require.Len(t, got2[legB], 1)
	require.InDelta(t, 120, got2[legA][0], 50, "each leg is sampled on its own frame's age")
	require.InDelta(t, 320, got2[legB][0], 50)
}

// TestIndependentLegSeriesAreNotRuledShared checks independent series stay apart and equal
// ones are grouped.
func TestIndependentLegSeriesAreNotRuledShared(t *testing.T) {
	independent := func(t *testing.T) *RouteGroup {
		t.Helper()
		rg, ids := sbdSACKRig(t)
		a := []float64{50, 140, 50, 140, 50, 140, 50, 140} // a congested queue
		b := []float64{90, 90.5, 90, 90.5, 90, 90.5, 90, 90.5}
		for i := range a {
			sbdSACK(rg, ids[0], a[i])
			sbdSACK(rg, ids[1], b[i])
		}
		sbdTick(rg, ids, 5_000_000, 5_000_000)
		return rg
	}
	rg := independent(t)
	require.False(t, rg.mux.isLegStandby(1), "two independent series are two pipes")
	require.Zero(t, countEvents(rg, MuxEventLegParked))
	require.Zero(t, countEvents(rg, MuxEventSBDRuling), "and there is no ruling to record either")

	rg2, ids2 := sbdSACKRig(t)
	same := []float64{50, 140, 50, 140, 50, 140, 50, 140}
	for i := range same {
		sbdSACK(rg2, ids2[0], same[i])
		sbdSACK(rg2, ids2[1], same[i])
	}
	sbdTick(rg2, ids2, 5_000_000, 5_000_000)
	require.True(t, rg2.mux.isLegStandby(1), "one series on both legs is the shared-bottleneck signature")
}
