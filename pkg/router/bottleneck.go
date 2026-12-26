// Package router pkg/router/bottleneck.go c2-net-routing
package router

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// Shared-bottleneck detection (RFC 8382) for mux legs. Legs behind one queue show the same
// delay-variation statistics, sampled from pong RTTs and newly SACKed frames only.

const (
	// sbdWindowSamples is the per-leg window of delay samples behind the statistics, about 4
	// minutes on pongs alone and ~0.4s while SACKs feed it. A tuning value, not a gate.
	sbdWindowSamplesDefault = 8
	// sbdMinSamples is the fewest samples before a leg may be grouped. Below it the leg stays
	// alone, so capacity is never collapsed on a guess. Live value is SBDMinSamples().
	sbdMinSamplesDefault = 4
	// sbdSampleInterval is the minimum spacing of per-SACK delay samples on one leg, so one
	// burst cannot fill the whole window. Live value is SBDSampleInterval().
	sbdSampleIntervalDefault = 50 * time.Millisecond
	// sbdSkewTol is the largest skew difference for two legs to be co-bottlenecked. skew_est
	// is in [-1, 1].
	sbdSkewTolDefault = 0.5
	// sbdCVTolFrac is the largest relative difference in coefficient of variation. CV makes the
	// test independent of base RTT.
	sbdCVTolFracDefault = 0.5
	// sbdFreqTol is the largest difference in mean-crossing frequency (0..1). It is wide because
	// the coarse pong cadence gives small windows.
	sbdFreqTolDefault = 0.4
)

// sbdWindow is a ring of one leg's latest RTT samples in ms. It is not safe for concurrent
// use, so the caller holds RouteGroup.legLivenessMu.
type sbdWindow struct {
	buf  []float64
	next int
	n    int
}

// newSBDWindow returns an empty window sized to sbdWindowSamples.
func newSBDWindow() *sbdWindow {
	return &sbdWindow{buf: make([]float64, routersettings.SBDWindowSamples.Int())}
}

// push appends one delay sample in ms, overwriting the oldest when full. Non-positive
// samples are ignored so a stray zero cannot skew the stats.
func (w *sbdWindow) push(sampleMs float64) {
	if w == nil || sampleMs <= 0 {
		return
	}
	if len(w.buf) == 0 {
		w.buf = make([]float64, routersettings.SBDWindowSamples.Int())
	}
	w.buf[w.next] = sampleMs
	w.next = (w.next + 1) % len(w.buf)
	if w.n < len(w.buf) {
		w.n++
	}
}

// samples returns a copy of the window's live samples in chronological order
// (oldest first), so callers can compute order-dependent statistics (freq_est).
func (w *sbdWindow) samples() []float64 {
	if w == nil || w.n == 0 {
		return nil
	}
	out := make([]float64, 0, w.n)
	if w.n < len(w.buf) {
		// Not yet wrapped: live samples are buf[0:n] in order.
		out = append(out, w.buf[:w.n]...)
		return out
	}
	// Wrapped: oldest is at next, read around the ring.
	for i := 0; i < len(w.buf); i++ {
		out = append(out, w.buf[(w.next+i)%len(w.buf)])
	}
	return out
}

// sbdStats holds the RFC 8382 summary statistics of one leg's OWD window.
type sbdStats struct {
	// n is how many samples the statistics were computed over.
	n int
	// mean is the mean OWD (ms).
	mean float64
	// variance is the population variance of the OWD samples (ms^2).
	variance float64
	// cv is the coefficient of variation (stddev/mean), the scale-invariant
	// spread used for grouping. 0 when mean<=0.
	cv float64
	// skew is RFC 8382 skew_est, (#below-mean - #above-mean)/n. It tends positive behind a real
	// bottleneck.
	skew float64
	// freq is RFC 8382's freq_est proxy: the fraction of consecutive-sample steps
	// that cross the mean (0..1) — the queue's oscillation frequency.
	freq float64
}

// computeSBDStats computes the summary statistics of one leg's OWD samples
// (chronological order). Returns n=0 (and zero stats) for an empty input.
func computeSBDStats(samples []float64) sbdStats {
	n := len(samples)
	if n == 0 {
		return sbdStats{}
	}
	var sum float64
	for _, s := range samples {
		sum += s
	}
	mean := sum / float64(n)

	var sqSum float64
	var below, above int
	for _, s := range samples {
		d := s - mean
		sqSum += d * d
		// A small dead-band around the mean keeps float noise on a flat series
		// from registering as skew/crossings.
		switch {
		case s < mean-sbdMeanEps(mean):
			below++
		case s > mean+sbdMeanEps(mean):
			above++
		}
	}
	variance := sqSum / float64(n)
	std := math.Sqrt(variance)
	cv := 0.0
	if mean > 0 {
		cv = std / mean
	}
	skew := float64(below-above) / float64(n)

	// freq_est: fraction of consecutive steps whose (sample-mean) sign flips.
	crossings := 0
	if n > 1 {
		prev := samples[0] - mean
		for i := 1; i < n; i++ {
			cur := samples[i] - mean
			if (prev < 0 && cur > 0) || (prev > 0 && cur < 0) {
				crossings++
			}
			// Carry the last non-zero sign so a sample sitting exactly on the mean
			// doesn't reset the oscillation count.
			if cur != 0 {
				prev = cur
			}
		}
	}
	freq := 0.0
	if n > 1 {
		freq = float64(crossings) / float64(n-1)
	}

	return sbdStats{n: n, mean: mean, variance: variance, cv: cv, skew: skew, freq: freq}
}

// sbdMeanEps is the dead band around the mean, a fraction of the mean plus an absolute floor
// for near-zero means.
func sbdMeanEps(mean float64) float64 {
	return math.Max(0.001, 1e-6*math.Abs(mean))
}

// sbdSimilar reports a shared bottleneck when both legs have enough samples and skew, CV and
// frequency all agree, so a match on one axis is not enough.
func sbdSimilar(a, b sbdStats) bool {
	minN := SBDMinSamples()
	if a.n < minN || b.n < minN {
		return false
	}
	if math.Abs(a.skew-b.skew) > routersettings.SBDSkewTol.Ratio() {
		return false
	}
	if math.Abs(a.freq-b.freq) > routersettings.SBDFreqTol.Ratio() {
		return false
	}
	maxCV := math.Max(a.cv, b.cv)
	if maxCV < 1e-9 {
		// Two flat series carry no evidence of a shared queue, so they are not merged.
		return false
	}
	if math.Abs(a.cv-b.cv)/maxCV > routersettings.SBDCVTolFrac.Ratio() {
		return false
	}
	return true
}

// groupLegsBySBD returns group ids parallel to stats, each the lowest leg index in its group.
// Single-linkage may chain, and a leg with too few samples stays alone.
func groupLegsBySBD(stats []sbdStats) []int {
	return groupLegsBySBDExcept(stats, nil)
}

// groupLegsBySBDExcept is groupLegsBySBD with a per-pair veto, for pairs a park trial proved
// independent whose suppression window has not expired.
func groupLegsBySBDExcept(stats []sbdStats, blocked func(i, j int) bool) []int {
	n := len(stats)
	groups := make([]int, n)
	// Union-find parent array; each leg starts as its own root.
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	find := func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		// Point the larger root at the smaller so the canonical id is the smallest
		// index in the merged set.
		if ra < rb {
			parent[rb] = ra
		} else {
			parent[ra] = rb
		}
	}
	for i := range n {
		for j := i + 1; j < n; j++ {
			if blocked != nil && blocked(i, j) {
				continue
			}
			if sbdSimilar(stats[i], stats[j]) {
				union(i, j)
			}
		}
	}
	for i := range n {
		groups[i] = find(i)
	}
	return groups
}

// bottleneckLeg is one leg's input to the distinct-group admission decision.
type bottleneckLeg struct {
	idx     int
	group   int    // shared-bottleneck group id (from groupLegsBySBD)
	standby bool   // already a warm standby (only ACTIVE legs are considered)
	primary bool   // the primary leg (index 0) — never parked, always the keeper
	goodput uint64 // recent delivered bytes; higher = better keeper
	latMs   float64
}

// pickBottleneckDemotions returns the active legs to park, leaving one per group: the primary
// if present, else best goodput, then latency, then index. The primary is never parked.
func pickBottleneckDemotions(legs []bottleneckLeg) []int {
	// Bucket active legs by group.
	byGroup := make(map[int][]bottleneckLeg)
	for _, l := range legs {
		if l.standby {
			continue
		}
		byGroup[l.group] = append(byGroup[l.group], l)
	}
	var demote []int
	for _, members := range byGroup {
		if len(members) < 2 {
			continue // a distinct pipe with one active leg — nothing to collapse
		}
		keeper := -1
		for i, m := range members {
			switch {
			case m.primary:
				keeper = i // primary always wins
			case keeper == -1:
				keeper = i
			case members[keeper].primary:
				// keeper already the primary; leave it
			case betterKeeper(m, members[keeper]):
				keeper = i
			}
		}
		for i, m := range members {
			if i == keeper || m.primary {
				continue
			}
			demote = append(demote, m.idx)
		}
	}
	slices.Sort(demote)
	return demote
}

// betterKeeper reports whether leg a is a better active representative than b:
// higher goodput, then lower latency, then lower index.
func betterKeeper(a, b bottleneckLeg) bool {
	if a.goodput != b.goodput {
		return a.goodput > b.goodput
	}
	if a.latMs > 0 && b.latMs > 0 && a.latMs != b.latMs {
		return a.latMs < b.latMs
	}
	return a.idx < b.idx
}

// A shared-bottleneck park is a trial, since delays can co-vary without a shared pipe. If
// goodput falls with the leg out, it is unparked and the pair is exempt for a backoff.

const (
	// sbdTrialWindow is how long a park holds before goodput is read, at the first data-progress
	// tick after it. Live value is SBDTrialWindow().
	sbdTrialWindowDefault = 3 * time.Second
	// sbdTrialLoss is the fraction of goodput a park may cost before it is judged wrong. It sits
	// above bulk-transfer noise. Live value is SBDTrialLoss().
	sbdTrialLossDefault = 0.15
	// sbdBackoff is how long a pair whose park trial failed is exempt from merging. Live value
	// is SBDBackoff().
	sbdBackoffDefault = 5 * time.Minute
	// sbdBackoffMax caps the backoff doubling, so a misjudged pair is never suppressed forever.
	sbdBackoffMax = time.Hour
	// sbdMinEvidenceRate is the group rate (B/s) needed before a ruling may park a leg. Idle
	// legs co-vary trivially and an idle park can never be refuted by its trial.
	sbdMinEvidenceRateDefault = 64 << 10
	// sbdDemoteDefault lets a ruling park a leg. It is false because rulings measured wrong, and
	// off also means no grouping reaches the mux, since zero send weight is a park.
	sbdDemoteDefault = false
)

// sbdAggRate turns one data-progress tick's per-leg recv deltas into the group's B/s.
func sbdAggRate(recvDeltas map[uuid.UUID]uint64) float64 {
	if len(recvDeltas) == 0 {
		return 0
	}
	var total uint64
	for _, d := range recvDeltas {
		total += d
	}
	return float64(total) / routersettings.LegDataProgressInterval.Duration().Seconds()
}

// sbdTrialFailed reports whether goodput fell more than loss with the leg parked. A base
// rate of zero or less never fails, and evaluateSBDTrials holds such trials open.
func sbdTrialFailed(baseRate, trialRate, loss float64) bool {
	if baseRate <= 0 {
		return false
	}
	return trialRate < baseRate*(1-loss)
}

// nextSBDBackoff returns SBDBackoff() the first time, then double the previous window, capped
// at sbdBackoffMax.
func nextSBDBackoff(prev time.Duration) time.Duration {
	if prev <= 0 {
		return SBDBackoff()
	}
	d := min(prev*2, sbdBackoffMax)
	return d
}

// sbdPairKey identifies an unordered pair of legs by their transport IDs
// (transport IDs survive the leg-index shifts a rebuild causes).
type sbdPairKey struct{ a, b uuid.UUID }

// sbdPair normalizes two leg transport IDs into an order-independent key.
func sbdPair(x, y uuid.UUID) sbdPairKey {
	if bytes.Compare(x[:], y[:]) > 0 {
		x, y = y, x
	}
	return sbdPairKey{a: x, b: y}
}

// sbdGroupKeeper returns the active leg that idx was judged redundant against, or -1. A
// failed trial marks that pair independent.
func sbdGroupKeeper(legs []bottleneckLeg, demote []int, idx int) int {
	parked := make(map[int]struct{}, len(demote))
	for _, d := range demote {
		parked[d] = struct{}{}
	}
	group, found := 0, false
	for _, l := range legs {
		if l.idx == idx {
			group, found = l.group, true
			break
		}
	}
	if !found {
		return -1
	}
	for _, l := range legs {
		if l.idx == idx || l.standby || l.group != group {
			continue
		}
		if _, off := parked[l.idx]; off {
			continue
		}
		return l.idx
	}
	return -1
}

// sbdRulingReason renders a ruling with its numbers, for MuxEventSBDRuling. With demotion off
// it is the whole output. keeper < 0 drops the pairwise half.
func sbdRulingReason(idx, keeper int, groups []int, stats []sbdStats, rate, floor float64) string {
	group := -1
	if idx >= 0 && idx < len(groups) {
		group = groups[idx]
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "shared-bottleneck ruling (advisory — sbd_demote is off, nothing was parked): leg %d", idx)
	if keeper >= 0 && idx < len(stats) && keeper < len(stats) {
		a, k := stats[idx], stats[keeper]
		fmt.Fprintf(&b, " reads as co-bottlenecked with active leg %d in group %d — skew %.3f vs %.3f, cv %.3f vs %.3f, freq %.3f vs %.3f, mean %.1f vs %.1f ms over %d/%d samples",
			keeper, group, a.skew, k.skew, a.cv, k.cv, a.freq, k.freq, a.mean, k.mean, a.n, k.n)
	} else {
		fmt.Fprintf(&b, " reads as co-bottlenecked with a kept active leg in group %d", group)
	}
	fmt.Fprintf(&b, "; send-path delivered %.0f B/s (evidence floor %.0f B/s). Set --sbd-demote true on both ends to act on rulings like this one.", rate, floor)
	return b.String()
}
