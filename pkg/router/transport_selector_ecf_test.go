package router

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// leg is a small ecfLegState constructor for the table tests.
func ecfLeg(rttMs, jitterMs, cwndBytes, inflightBytes float64, ready bool) ecfLegState {
	return ecfLegState{
		rttMs:         rttMs,
		jitterMs:      jitterMs,
		cwndBytes:     cwndBytes,
		inflightBytes: inflightBytes,
		ready:         ready,
	}
}

// TestECFPick is a table test of ecfPick. The backlog is encoded as the fast leg's
// inflightBytes.
func TestECFPick(t *testing.T) {
	tests := []struct {
		name    string
		legs    []ecfLegState
		waiting bool
		want    int
		wantW   bool // expected waiting latch afterwards
	}{
		{
			name: "no ready leg returns -1",
			legs: []ecfLegState{
				ecfLeg(10, 0, 1000, 0, false),
				ecfLeg(100, 0, 1000, 0, false),
			},
			want: -1,
		},
		{
			name: "single ready leg is chosen",
			legs: []ecfLegState{
				ecfLeg(10, 0, 1000, 5000, true), // saturated but only option
			},
			want:  0,
			wantW: false,
		},
		{
			name: "fast leg not saturated: use it, ignore slow leg",
			legs: []ecfLegState{
				ecfLeg(10, 0, 10000, 0, true), // room to spare
				ecfLeg(100, 0, 10000, 0, true),
			},
			want:  0,
			wantW: false,
		},
		{
			name: "unknown-capacity fast leg (cold start) is used",
			legs: []ecfLegState{
				ecfLeg(10, 0, 0, 0, true), // cwnd unknown -> never saturated
				ecfLeg(100, 0, 10000, 0, true),
			},
			want:  0,
			wantW: false,
		},
		{
			// A saturated fast leg still drains far sooner than the 10x-RTT leg delivers one frame, so
			// ECF must not use the slow leg.
			name: "fast + 10x-RTT slow under moderate backlog: hold on fast, not slow",
			legs: []ecfLegState{
				ecfLeg(10, 0, 10000, 20000, true), // saturated, k=20000, n=3, n*rttF=30
				ecfLeg(100, 0, 1e9, 0, true),      // slow leg, rttS=100
			},
			want:  0, // 30 < 100 -> hold on fast
			wantW: true,
		},
		{
			// With a huge backlog the fast leg drains later than the slow leg delivers, so spill.
			name: "fast + 10x-RTT slow under huge backlog: spill to slow",
			legs: []ecfLegState{
				ecfLeg(10, 0, 10000, 200000, true), // k=200000, n=21, n*rttF=210
				ecfLeg(100, 0, 1e9, 0, true),       // rttS=100
			},
			want:  1, // 210 >= 100 -> spill
			wantW: false,
		},
		{
			// The jitter margin keeps the hold: rttS+d=160 and n*rttF=150 (k=140000, n=15).
			name: "jitter margin keeps a borderline frame on the fast leg",
			legs: []ecfLegState{
				ecfLeg(10, 0, 10000, 140000, true), // n=15, n*rttF=150
				ecfLeg(100, 60, 1e9, 0, true),      // rttS=100, jitter 60 -> d=60
			},
			want:  0, // 150 < 160 -> hold
			wantW: true,
		},
		{
			// A saturated fast leg spills to the lowest-RTT candidate with capacity, leg 1 here.
			name: "spill picks the lowest-RTT candidate with capacity",
			legs: []ecfLegState{
				ecfLeg(10, 0, 1000, 500000, true), // hopelessly backlogged -> spill
				ecfLeg(50, 0, 1e9, 0, true),
				ecfLeg(80, 0, 1e9, 0, true),
			},
			want:  1,
			wantW: false,
		},
		{
			// A saturated fast leg with NO spill target that has capacity
			// stays on the fast leg (filter variant never returns NO-LEG).
			name: "all legs saturated: stay on fast leg",
			legs: []ecfLegState{
				ecfLeg(10, 0, 1000, 500000, true),
				ecfLeg(100, 0, 1000, 500000, true),
			},
			want:  0,
			wantW: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := tt.waiting
			got := ecfPick(tt.legs, tt.waiting, &w)
			assert.Equal(t, tt.want, got, "chosen leg")
			if tt.want >= 0 {
				assert.Equal(t, tt.wantW, w, "waiting latch")
			}
		})
	}
}

// TestECFPick_Hysteresis checks that while waiting is latched the slow leg's estimate is
// inflated, so a frame that would spill is held.
func TestECFPick_Hysteresis(t *testing.T) {
	// n*rttF=105 and rttS+d=100, so without hysteresis it spills (leg 1) and with it
	// 105 < 125 holds (leg 0).
	legs := []ecfLegState{
		ecfLeg(10, 0, 10000, 95000, true),
		ecfLeg(100, 0, 1e9, 0, true),
	}

	got := ecfPick(legs, false, nil)
	assert.Equal(t, 1, got, "without hysteresis: spill to slow leg")

	got = ecfPick(legs, true, nil)
	assert.Equal(t, 0, got, "with hysteresis latched: hold on fast leg")
}

// TestSelectECF_Integration checks SetECFState plus SelectForPayload routes through ECF and
// charges the chosen leg.
func TestSelectECF_Integration(t *testing.T) {
	ts := newTransportSelector()
	ts.SetMode(WeightModeECF)

	// Two legs; the fast leg (0) has ample capacity, so every DATA frame
	// should land on it until it saturates.
	ts.SetECFState([]ecfLegState{
		{rttMs: 10, cwndBytes: 1e9, rateBps: 0, ready: true},
		{rttMs: 100, cwndBytes: 1e9, rateBps: 0, ready: true},
	})

	payload := make([]byte, 512)
	for range 50 {
		idx := ts.SelectForPayload(payload)
		require.Equal(t, 0, idx, "fast leg with capacity should always win")
	}

	// The fast leg should now show accumulated inflight; the slow leg none.
	ts.mu.RLock()
	fastInflight := ts.ecfLegs[0].inflightBytes
	slowInflight := ts.ecfLegs[1].inflightBytes
	ts.mu.RUnlock()
	assert.Greater(t, fastInflight, 0.0, "chosen leg accrues inflight bytes")
	assert.Equal(t, 0.0, slowInflight, "unchosen leg accrues nothing")
}

// TestSelectECF_SpillsWhenFastSaturated checks that a saturated fast leg with a large
// backlog spills to the slower ready leg.
func TestSelectECF_SpillsWhenFastSaturated(t *testing.T) {
	ts := newTransportSelector()
	ts.SetMode(WeightModeECF)

	// Rate 0 so time-drain cannot clear the fast leg's huge backlog, which makes it spill.
	ts.SetECFState([]ecfLegState{
		{rttMs: 10, cwndBytes: 1000, inflightBytes: 200000, rateBps: 0, ready: true},
		{rttMs: 100, cwndBytes: 1e9, rateBps: 0, ready: true},
	})

	idx := ts.SelectForPayload(make([]byte, 512))
	assert.Equal(t, 1, idx, "saturated fast leg under huge backlog spills to slow leg")
}

// TestSelectECF_BootstrapFallsBackToSchedule confirms that with no ECF state
// the selector falls back to the schedule (never panics / returns garbage).
func TestSelectECF_BootstrapFallsBackToSchedule(t *testing.T) {
	ts := newTransportSelector()
	ts.SetMode(WeightModeECF)
	// No SetECFState call: ecfLegs empty. Provide a schedule via a fake rebuild
	// by directly seeding the schedule the way Rebuild would for live legs.
	ts.mu.Lock()
	ts.schedule = []int{0, 1}
	ts.mu.Unlock()

	idx := ts.SelectECF(512)
	assert.Contains(t, []int{0, 1}, idx, "bootstrap falls back to a schedule index")
}

// TestECFSaturated_CongestionShed checks that an RTT far above baseline counts as saturated
// even with cwnd headroom.
func TestECFSaturated_CongestionShed(t *testing.T) {
	// Baseline 50ms, cwnd 1MB, only 1KB in flight: normally wide-open.
	healthy := ecfLegState{rttMs: 60, rttMinMs: 50, cwndBytes: 1e6, inflightBytes: 1000}
	assert.False(t, ecfSaturated(healthy), "leg near its baseline RTT is not saturated")

	// Same leg, live RTT now 5x baseline (queue building): shed it.
	congested := ecfLegState{rttMs: 250, rttMinMs: 50, cwndBytes: 1e6, inflightBytes: 1000}
	assert.True(t, ecfSaturated(congested), "leg whose RTT ballooned past its baseline sheds load")

	// Without a baseline (rttMinMs 0) the congestion check is disabled.
	noBaseline := ecfLegState{rttMs: 250, rttMinMs: 0, cwndBytes: 1e6, inflightBytes: 1000}
	assert.False(t, ecfSaturated(noBaseline), "no baseline -> no congestion shed")
}

// TestECFSaturated_ColdBootstrap checks that an unknown-capacity leg is usable only up to
// the probe budget.
func TestECFSaturated_ColdBootstrap(t *testing.T) {
	cold := ecfLegState{rttMs: 80, cwndBytes: 0, inflightBytes: 0}
	assert.False(t, ecfSaturated(cold), "cold leg with no backlog is usable")

	probed := ecfLegState{rttMs: 80, cwndBytes: 0, inflightBytes: ecfColdBootstrapBytesDefault}
	assert.True(t, ecfSaturated(probed), "cold leg spills once its probe budget is spent")
}

// TestSelectECF_ColdStartFansOut checks that a cold fast leg with its probe budget used
// spills to a similar-RTT sibling.
func TestSelectECF_ColdStartFansOut(t *testing.T) {
	ts := newTransportSelector()
	ts.SetMode(WeightModeECF)
	ts.SetECFState([]ecfLegState{
		{rttMs: 40, cwndBytes: 0, inflightBytes: ecfColdBootstrapBytesDefault, ready: true},
		{rttMs: 45, cwndBytes: 0, inflightBytes: 0, ready: true},
	})
	idx := ts.SelectForPayload(make([]byte, 512))
	assert.Equal(t, 1, idx, "cold fast leg past its probe budget spills to the sibling leg")
}

// TestSelectECF_ColdStartHoldsFarSlowerLeg checks that a cold fast leg past its budget
// still holds rather than spill to a 3x RTT leg.
func TestSelectECF_ColdStartHoldsFarSlowerLeg(t *testing.T) {
	ts := newTransportSelector()
	ts.SetMode(WeightModeECF)
	ts.SetECFState([]ecfLegState{
		{rttMs: 40, cwndBytes: 0, inflightBytes: ecfColdBootstrapBytesDefault, ready: true},
		{rttMs: 300, cwndBytes: 0, inflightBytes: 0, ready: true},
	})
	idx := ts.SelectForPayload(make([]byte, 512))
	assert.Equal(t, 0, idx, "cold fast leg holds rather than spill to a 3x-slower leg")
}
