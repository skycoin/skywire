// Package router pkg/router/mux_scheduler.go c2-net-routing
package router

import (
	"math"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// OTIAS (Yang et al.) and STMS (Shi et al., USENIX ATC 2018) mux schedulers over ECF's
// per-leg estimates, with no wire change. STMS, unlike ECF, never holds back a slow leg.

// schedDefaultRttMs is the RTT (ms) assumed for a leg with no sample, so its arrival
// estimate is finite.
const schedDefaultRttMs = 100.0

// legArrivalMs estimates ms until delivery, backlog drain plus RTT/2. A leg with no rate
// uses the cold-probe budget, so cold start still fans out.
func legArrivalMs(l ecfLegState) float64 {
	rtt := l.rttMs
	if rtt <= 0 {
		rtt = schedDefaultRttMs
	}
	rate := l.rateBps
	if rate <= 0 {
		rate = float64(routersettings.EcfColdBootstrapBytes.Bytes()) / (rtt / 1000.0)
	}
	queueMs := 0.0
	if rate > 0 {
		queueMs = l.inflightBytes / rate * 1000.0
	}
	return queueMs + rtt/2.0
}

// otiasPick returns the ready leg with the earliest arrival, or -1. Ties go to the lower
// index. The caller must charge the leg's in-flight bytes.
func otiasPick(legs []ecfLegState) int {
	best := -1
	bestArr := math.MaxFloat64
	for i := range legs {
		if !legs[i].ready {
			continue
		}
		arr := legArrivalMs(legs[i])
		if best < 0 || arr < bestArr {
			best = i
			bestArr = arr
		}
	}
	return best
}

// stmsPick uses the fast leg while its window has room, then the soonest slow leg with room,
// else the fast leg. It returns -1 if none is ready.
func stmsPick(legs []ecfLegState) int {
	// Fast leg = lowest-RTT ready leg; unknown-RTT legs are worst candidates.
	fast := -1
	for i := range legs {
		if !legs[i].ready {
			continue
		}
		if fast < 0 || ecfBetterRTT(legs[i], legs[fast]) { //nolint:gosec // fast is in range or <0
			fast = i
		}
	}
	if fast < 0 {
		return -1
	}
	// Earlier data on the fast leg: keep filling its send window first.
	if !ecfSaturated(legs[fast]) {
		return fast
	}
	// Fast window full: place the later data on the soonest-arriving slower leg
	// that still has window room. No hold-back decline (the ECF distinction).
	best := -1
	bestArr := math.MaxFloat64
	for i := range legs {
		if i == fast || !legs[i].ready || ecfSaturated(legs[i]) {
			continue
		}
		arr := legArrivalMs(legs[i])
		if best < 0 || arr < bestArr {
			best = i
			bestArr = arr
		}
	}
	if best < 0 {
		// Every ready leg saturated: queue on the fast leg's transport.
		return fast
	}
	return best
}
