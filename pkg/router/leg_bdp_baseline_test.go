package router

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestSendWindowFollowsFeedbackDelayOverFirstHopBaseline checks cwnd follows send-to-ack
// delay while its baseline stays the first hop, which our own queue cannot inflate.
func TestSendWindowFollowsFeedbackDelayOverFirstHopBaseline(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 1)
	m := rg.mux
	tpID := mts[0].Entry.ID
	mts[0].SetLatency(40) // first hop: 40 ms, and it stays 40 ms

	const delivPerSec = 1 << 20 // a constant 1 MiB/s of SACK-proven delivery
	var acked uint64

	// step advances one second of delivery at adMs and returns the window and feedback delay.
	// The EWMA lags each sample.
	step := func(adMs float64) (cwnd, fb float64) {
		t.Helper()
		if adMs > 0 {
			m.recordAckDelayTp(tpID, time.Duration(adMs)*time.Millisecond)
		}
		fb = m.ackDelayMsTp(tpID)
		acked += delivPerSec
		m.retxBuf.mu.Lock()
		m.retxBuf.ackedByTp[tpID] = acked
		m.retxBuf.mu.Unlock()
		// Pin the measurement interval to exactly one second so the delivery
		// rate the refresh computes is the constant above.
		m.legMu.Lock()
		if m.legs[0].ecfLastAckedBytes != 0 {
			m.legs[0].ecfLastAckedNano = time.Now().Add(-time.Second).UnixNano()
		}
		m.legMu.Unlock()
		m.refreshLegWindows(tpLegs(mts))
		return ecfStatesOf(m)[0].cwndBytes, fb
	}

	step(200) // seeds the acked snapshot; the next refresh is the first measured one
	var last float64
	for _, ad := range []float64{200, 400, 800, 1500, 3000} {
		got, fb := step(ad)
		want := delivPerSec * fb / 1000.0 * ecfWindowMarginDefault
		if want > ecfMaxWindowBytesDefault {
			want = ecfMaxWindowBytesDefault
		}
		require.InDelta(t, want, got, want*0.05,
			"the window must be the delivered rate over the %g ms feedback delay", fb)
		require.Greater(t, got, last, "a longer feedback delay must not shrink the window")
		last = got
	}
	require.Greater(t, last, delivPerSec*0.040*ecfWindowMarginDefault*10,
		"a 470ms-class path must not be sized as if it were its 40 ms first hop")

	// ...while the baseline it is anchored to never left the first hop.
	m.legMu.Lock()
	hopMin := m.legs[0].ecfHopRttMinMs
	m.legMu.Unlock()
	require.InDelta(t, 40.0, hopMin, 1.0,
		"the BDP baseline is the first-hop minimum, which a queue cannot inflate")

	// The end-to-end basis the ECF pick, the RACK threshold and the latency
	// band read is still the combined value #4970 put there.
	require.Greater(t, ecfStatesOf(m)[0].rttMs, 500.0,
		"ecfRttMs stays on the end-to-end feedback delay")

	// After ackDelayStale of quiet the estimate expires, so sizing returns to the 40ms first
	// hop. Aged by hand here.
	m.ackDelayByTpMu.Lock()
	m.ackDelayByTp[tpID].lastNano = time.Now().Add(-ackDelayStale - time.Second).UnixNano()
	m.ackDelayByTpMu.Unlock()
	require.Zero(t, m.ackDelayMsTp(tpID), "a stale estimate describes a queue that has drained")

	got, _ := step(0)
	require.InDelta(t, delivPerSec*0.040*ecfWindowMarginDefault, got, float64(delivPerSec)*0.05,
		"once the ack-delay estimate expires the window is sized on the first hop again")
}

// TestAckDelayEstimateExpiresWhenIdle checks that after idle the next sample seeds the
// estimate whole and does not average with the stale value.
func TestAckDelayEstimateExpiresWhenIdle(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 1)
	m := rg.mux
	tpID := mts[0].Entry.ID

	m.recordAckDelayTp(tpID, 200*time.Millisecond)
	m.recordAckDelayTp(tpID, 3*time.Second)
	require.Greater(t, m.ackDelayMsTp(tpID), 1000.0)

	// Age the estimate past ackDelayStale: the transfer ended, the queue drained.
	m.ackDelayByTpMu.Lock()
	m.ackDelayByTp[tpID].lastNano = time.Now().Add(-ackDelayStale - time.Second).UnixNano()
	m.ackDelayByTpMu.Unlock()
	require.Zero(t, m.ackDelayMsTp(tpID), "a stale estimate describes a queue that has drained")

	// The next transfer measures its own delay from scratch.
	m.recordAckDelayTp(tpID, 250*time.Millisecond)
	require.InDelta(t, 250.0, m.ackDelayMsTp(tpID), 1.0,
		"the first sample after an idle gap seeds the estimate whole")
}
