// Package router pkg/router/leg_rtt_window.go c2-net-routing
package router

import "time"

// Windowed minimum RTT per leg for the latency band. Queueing only adds delay, so the
// minimum is not inflated by load and a busy leg is not parked.
const (
	// legRTTMinWindow matches legParkMinHold, so a leg must look bad as long as a park lasts.
	legRTTMinWindow = 30 * time.Second
	// legRTTMinSamplesCap bounds the samples kept per leg.
	legRTTMinSamplesCap = 64
)

// legRTTSample is one raw end-to-end round-trip sample with its arrival time.
type legRTTSample struct {
	ms float64
	at time.Time
}

// legRTTWindow is one leg's raw RTT samples in arrival order. Not safe for concurrent use,
// so RouteGroup holds legLivenessMu.
type legRTTWindow struct {
	s []legRTTSample
}

// push records one sample (ms) and evicts everything older than legRTTMinWindow.
// Non-positive samples are ignored.
func (w *legRTTWindow) push(sampleMs float64, now time.Time) {
	if w == nil || sampleMs <= 0 {
		return
	}
	w.s = append(w.s, legRTTSample{ms: sampleMs, at: now})
	w.evict(now)
}

// evict drops samples that fell out of the window and caps the retained count.
func (w *legRTTWindow) evict(now time.Time) {
	cutoff := now.Add(-legRTTMinWindow)
	i := 0
	for i < len(w.s) && w.s[i].at.Before(cutoff) {
		i++
	}
	if i > 0 {
		w.s = append(w.s[:0], w.s[i:]...)
	}
	if over := len(w.s) - legRTTMinSamplesCap; over > 0 {
		w.s = append(w.s[:0], w.s[over:]...)
	}
}

// minMs returns the smallest sample in the window, or 0 if none. It does not evict, so it is
// usable from a read path.
func (w *legRTTWindow) minMs(now time.Time) float64 {
	if w == nil {
		return 0
	}
	cutoff := now.Add(-legRTTMinWindow)
	best := 0.0
	for _, s := range w.s {
		if s.at.Before(cutoff) {
			continue
		}
		if best == 0 || s.ms < best {
			best = s.ms
		}
	}
	return best
}
