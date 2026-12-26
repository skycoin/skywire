// Package router pkg/router/transport_selector.go c2-net-routing
package router

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/transport"
)

// WeightMode controls how the transport selector distributes packets.
type WeightMode int

const (
	// WeightModeAuto uses latency-based weighting (faster transports get more packets).
	// Falls back to equal round-robin when no latency data is available.
	WeightModeAuto WeightMode = iota
	// WeightModeEqual distributes packets equally across all transports (round-robin).
	WeightModeEqual
	// WeightModeExplicit uses the operator's fractional weights, normalized into a schedule at
	// Rebuild. Set by the policy DSL's distribution="weighted: f1, f2, ...".
	WeightModeExplicit
	// WeightModeSizeThreshold sends packets over sizeThreshold on leg 0 and smaller ones round
	// robin on the rest. Use SelectForSize, since Select() returns leg 0.
	WeightModeSizeThreshold
	// WeightModeSticky5Tuple hashes the IPv4 5-tuple so a flow stays on one leg. Use
	// SelectForPayload. Non-IPv4 payloads hash their prefix.
	WeightModeSticky5Tuple
	// WeightModeLatencyAdaptive picks the live leg with the lowest GetLatency() per packet, so a
	// leg whose RTT spikes loses traffic at once. It scans all legs each time.
	WeightModeLatencyAdaptive
	// WeightModeDSCPPriority sends packets with IPv4 DSCP >= threshold on leg 0 and round-robins
	// the rest. Non-IPv4 payloads round-robin.
	WeightModeDSCPPriority
	// WeightModeCapacity weights legs by measured throughput with a floor per live leg, unlike
	// Auto's inverse latency, which starves fat slow legs. Starts as equal round-robin.
	WeightModeCapacity
	// WeightModeECF (Lim et al., CoNEXT 2017) spills to a slower leg only if it would deliver
	// sooner than the fast leg drains, using a rate*RTT window since there is no cwnd.
	WeightModeECF
	// WeightModeOTIAS (Yang et al.) assigns each segment to the leg with the soonest estimated
	// arrival, queueing delay plus RTT/2.
	WeightModeOTIAS
	// WeightModeSTMS (Shi et al., USENIX ATC 2018) fills the fast leg's window with earlier
	// data and puts later data on slower legs for the reorder buffer to absorb.
	WeightModeSTMS
)

// ECF (WeightModeECF) tuning constants. Starting values — expect a live-tuning
// pass. See ecfPick for how each is used.
const (
	// ecfBeta is the ECF hysteresis. After holding on the fast leg, the slow leg's estimate is
	// inflated by (1+ecfBeta) so a marginal leg does not flap.
	ecfBetaDefault = 0.25
	// ecfDefaultFrameBytes is the in-flight charge for a frame of unknown size. It is only a
	// defensive fallback.
	ecfDefaultFrameBytesDefault = 1024
	// ecfRttAlpha and ecfJitterAlpha weight the newest sample in the per-leg RTT and jitter
	// EWMAs (see route_mux.go rebuildWeights).
	ecfRttAlphaDefault    = 0.3
	ecfJitterAlphaDefault = 0.3
	// ecfColdBootstrapBytes caps what an unmeasured leg may carry before it counts as
	// saturated, so cold start spreads over legs instead of stalling one.
	ecfColdBootstrapBytesDefault = 64 * 1024
	// ecfCongestRttFactor marks a leg saturated once mean RTT exceeds this multiple of its
	// minimum, since a growing RTT would otherwise raise its apparent capacity.
	ecfCongestRttFactorDefault = 4.0
	// ecfRttMinCreep is the per-refresh (~5s) fraction by which baseline RTT rises toward the
	// mean, so it tracks a lasting latency rise.
	ecfRttMinCreepDefault = 0.02
)

// ecfLegState is the per-leg ECF snapshot, indexed like the legs. SetECFState refreshes
// it, while the selector maintains inflightBytes across refreshes.
type ecfLegState struct {
	// rttMs is the end-to-end feedback delay in ms, an EWMA of max(transport RTT, send-to-ack
	// delay), since first-hop RTT understates multi-hop legs. 0 means unknown.
	rttMs float64
	// rttMinMs is the minimum observed end-to-end RTT in ms, used for cwndBytes and as the
	// congestion signal. 0 means unknown.
	rttMinMs float64
	// jitterMs is the ECF sigma: an EWMA of |sample-mean| RTT deviation, used
	// as the inter-leg jitter margin `d` in the hold-back predicate.
	jitterMs float64
	// rateBps is the leg's recent send goodput in bytes/sec (from the mux's
	// per-leg sent-byte delta over the refresh window); 0 = unknown.
	rateBps float64
	// cwndBytes is the bandwidth-delay product (rateBps * rttMs/1000). 0 means unknown and is
	// treated as unlimited, so a cold leg gets used and measured.
	cwndBytes float64
	// ready means the leg may be selected. selectTransport re-checks readiness after the pick,
	// so this is not the safety gate.
	ready bool
	// inflightBytes is the selector's estimate of bytes sent-but-not-yet-
	// delivered on this leg. NOT set by SetECFState — carried across refreshes.
	inflightBytes float64
	// delivBps is SACK-proven delivery in bytes/sec, unlike rateBps. delivKnown means it has
	// acked once, so 0 means nothing delivered. The schedulers do not read them.
	delivBps   float64
	delivKnown bool
}

// transportSelector picks transports weighted by latency, so faster ones get more packets.
// Without latency data it uses equal round-robin.
type transportSelector struct {
	mu       sync.RWMutex
	schedule []int // pre-computed selection sequence of transport indices
	counter  atomic.Uint32
	mode     WeightMode

	// Mode-specific config. Set via SetExplicitWeights or
	// SetSizeThreshold; the next Rebuild picks them up.
	explicitWeights []float64
	sizeThreshold   int
	dscpThreshold   int
	// smallLegSchedule is the round-robin over non-leg-0 transports for the size and DSCP modes.
	// It is built at Rebuild so selection stays lock-free.
	smallLegSchedule []int
	smallLegCounter  atomic.Uint32
	// liveLegs holds the indexes of serving transports for Sticky5Tuple and LatencyAdaptive.
	// Built at Rebuild time.
	liveLegs []int
	// liveTps holds the transports of liveLegs for latency lookups without taking the route
	// group's lock per packet.
	liveTps []*transport.ManagedTransport
	// capacityWeights is per-leg bytes moved since the last rebuild, for WeightModeCapacity. All
	// zero means an equal bootstrap.
	capacityWeights []float64
	// ecfLegs holds per-leg ECF state, guarded by ts.mu. SelectECF takes the write lock because
	// it changes inflightBytes.
	ecfLegs []ecfLegState
	// ecfWaiting latches ECF's hold-back (the paper's `waiting`), so the next pick inflates the
	// slow leg's estimate by (1+ecfBeta).
	ecfWaiting bool
	// ecfLastNano is the wall-clock (UnixNano) of the previous SelectECF call,
	// used to drain each leg's inflightBytes by its rate over the elapsed gap.
	ecfLastNano int64
	// realInflight is set once the mux supplies per-leg unacknowledged bytes
	// from its retx buffer (SetInflight); the rate-drain model is then bypassed.
	realInflight bool
}

func newTransportSelector() *transportSelector {
	return &transportSelector{mode: WeightModeAuto}
}

// SetExplicitWeights stores operator weights. Call Rebuild afterwards. It does not switch
// mode, so call SetMode(WeightModeExplicit) too.
func (ts *transportSelector) SetExplicitWeights(w []float64) {
	ts.mu.Lock()
	ts.explicitWeights = append([]float64(nil), w...)
	ts.mu.Unlock()
}

// SetCapacityWeights stores a copy of the per-leg throughput weights for
// WeightModeCapacity. Call Rebuild afterwards.
func (ts *transportSelector) SetCapacityWeights(w []float64) {
	ts.mu.Lock()
	ts.capacityWeights = append([]float64(nil), w...)
	ts.mu.Unlock()
}

// SetSizeThreshold sets the size boundary for WeightModeSizeThreshold. Call Rebuild
// afterwards for it to take effect.
func (ts *transportSelector) SetSizeThreshold(n int) {
	ts.mu.Lock()
	ts.sizeThreshold = n
	ts.mu.Unlock()
}

// SetDSCPThreshold stores the IPv4 DSCP boundary used by
// WeightModeDSCPPriority. Caller must call Rebuild afterwards.
func (ts *transportSelector) SetDSCPThreshold(n int) {
	ts.mu.Lock()
	ts.dscpThreshold = n
	ts.mu.Unlock()
}

// SetMode changes the weight mode and returns the previous mode.
func (ts *transportSelector) SetMode(mode WeightMode) WeightMode {
	ts.mu.Lock()
	prev := ts.mode
	ts.mode = mode
	ts.mu.Unlock()
	return prev
}

// Mode returns the current weight mode.
func (ts *transportSelector) Mode() WeightMode {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return ts.mode
}

// String renders the mode as the policy DSL's distribution token, so `visor state` shows
// what an operator would set.
func (m WeightMode) String() string {
	switch m {
	case WeightModeAuto:
		return "auto"
	case WeightModeEqual:
		return "round-robin"
	case WeightModeExplicit:
		return "weighted"
	case WeightModeSizeThreshold:
		return "size-threshold"
	case WeightModeSticky5Tuple:
		return "sticky:5tuple"
	case WeightModeLatencyAdaptive:
		return "latency-adaptive"
	case WeightModeDSCPPriority:
		return "dscp-priority"
	case WeightModeCapacity:
		return "capacity"
	case WeightModeECF:
		return "ecf"
	case WeightModeOTIAS:
		return "otias"
	case WeightModeSTMS:
		return "stms"
	}
	return "unknown"
}

// isPredictive reports whether the mode is ECF, OTIAS or STMS, which all use the per-leg
// ecfLegState snapshot instead of a schedule.
func (m WeightMode) isPredictive() bool {
	return m == WeightModeECF || m == WeightModeOTIAS || m == WeightModeSTMS
}

// SetECFState stores a copy of per-leg ECF state, keeping inflightBytes per leg index
// across refreshes. Call Rebuild afterwards.
func (ts *transportSelector) SetECFState(states []ecfLegState) {
	ts.mu.Lock()
	ns := make([]ecfLegState, len(states))
	copy(ns, states)
	for i := range ns {
		if i < len(ts.ecfLegs) {
			ns[i].inflightBytes = ts.ecfLegs[i].inflightBytes
		}
	}
	ts.ecfLegs = ns
	ts.mu.Unlock()
}

// Rebuild recomputes the schedule from current latencies. The caller must keep legs from
// being modified concurrently (RouteGroup.mu or equivalent).
func (ts *transportSelector) Rebuild(legs []groupLeg) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	n := len(legs)
	if n == 0 {
		ts.schedule = nil
		return
	}

	if n == 1 {
		ts.schedule = []int{0}
		return
	}

	// Equal mode: always round-robin regardless of latency
	if ts.mode == WeightModeEqual {
		schedule := make([]int, 0, n)
		for i := range legs {
			tp := legs[i].tp
			if tp != nil && !tp.Closed() {
				schedule = append(schedule, i)
			}
		}
		if len(schedule) == 0 {
			schedule = []int{0}
		}
		ts.schedule = schedule
		return
	}

	// Capacity mode weights live legs by throughput with a floor of 1. With no samples yet it
	// falls through to Auto, since an equal start stalls behind slow legs.
	if ts.mode == WeightModeCapacity {
		type liveLeg struct {
			idx int
			w   float64
		}
		live := make([]liveLeg, 0, n)
		maxW := 0.0
		for i := range legs {
			tp := legs[i].tp
			if tp == nil || tp.Closed() {
				continue
			}
			w := 0.0
			if i < len(ts.capacityWeights) && ts.capacityWeights[i] > 0 {
				w = ts.capacityWeights[i]
			}
			if w > maxW {
				maxW = w
			}
			live = append(live, liveLeg{idx: i, w: w})
		}
		// maxW 0 means no samples yet, so fall through to Auto. The len(live) check is a guard.
		if len(live) > 0 && maxW > 0 {
			// capacityBias caps the fattest leg's extra slots at 7 (up to 8:1) without starving a thin
			// leg.
			const capacityBias = 7
			schedule := make([]int, 0, len(live)*(capacityBias+1))
			for _, l := range live {
				count := 1 + int(float64(capacityBias)*(l.w/maxW)+0.5)
				for range count {
					schedule = append(schedule, l.idx)
				}
			}
			ts.schedule = schedule
			return
		}
		// else fall through to Auto (latency-weighted) cold-start.
	}

	// Explicit mode divides weights by the smallest positive one. Rounding, not truncating,
	// makes 0.3/0.1 give 3 despite float error.
	if ts.mode == WeightModeExplicit {
		if len(ts.explicitWeights) == 0 {
			// Misconfigured — fall back to equal.
			schedule := make([]int, 0, n)
			for i := range legs {
				tp := legs[i].tp
				if tp != nil && !tp.Closed() {
					schedule = append(schedule, i)
				}
			}
			if len(schedule) == 0 {
				schedule = []int{0}
			}
			ts.schedule = schedule
			return
		}
		minW := 0.0
		for _, w := range ts.explicitWeights {
			if w > 0 && (minW == 0 || w < minW) {
				minW = w
			}
		}
		if minW == 0 {
			minW = 1
		}
		schedule := make([]int, 0, 16)
		for i := range legs {
			tp := legs[i].tp
			if tp == nil || tp.Closed() {
				continue
			}
			w := minW // a leg without a weight gets the smallest share
			if i < len(ts.explicitWeights) && ts.explicitWeights[i] > 0 {
				w = ts.explicitWeights[i]
			}
			count := max(int(min(w/minW, explicitWeightRatioMax)+0.5), 1)
			for range count {
				schedule = append(schedule, i)
			}
		}
		if len(schedule) == 0 {
			schedule = []int{0}
		}
		ts.schedule = schedule
		return
	}

	// SizeThreshold keeps leg 0 as primary and round-robins the rest for small packets.
	// Select() without a size returns leg 0, the safer choice for control packets.
	if ts.mode == WeightModeSizeThreshold {
		ts.schedule = []int{0}
		smallSched := make([]int, 0, n-1)
		for i := range legs {
			tp := legs[i].tp
			if i == 0 {
				continue
			}
			if tp != nil && !tp.Closed() {
				smallSched = append(smallSched, i)
			}
		}
		if len(smallSched) == 0 {
			// Only one leg active — small packets ride leg 0 too.
			smallSched = []int{0}
		}
		ts.smallLegSchedule = smallSched
		return
	}

	// DSCPPriority uses the same split as SizeThreshold but gates on the IP DSCP at write time.
	if ts.mode == WeightModeDSCPPriority {
		ts.schedule = []int{0}
		smallSched := make([]int, 0, n-1)
		for i := range legs {
			tp := legs[i].tp
			if i == 0 {
				continue
			}
			if tp != nil && !tp.Closed() {
				smallSched = append(smallSched, i)
			}
		}
		if len(smallSched) == 0 {
			smallSched = []int{0}
		}
		ts.smallLegSchedule = smallSched
		return
	}

	// Build live-leg arrays for sticky, adaptive and predictive modes. The primary schedule is
	// also set as the Select() fallback for control frames and cold start.
	if ts.mode == WeightModeSticky5Tuple || ts.mode == WeightModeLatencyAdaptive || ts.mode.isPredictive() {
		live := make([]int, 0, n)
		liveTps := make([]*transport.ManagedTransport, 0, n)
		for i := range legs {
			tp := legs[i].tp
			if tp != nil && !tp.Closed() {
				live = append(live, i)
				liveTps = append(liveTps, tp)
			}
		}
		if len(live) == 0 {
			live = []int{0}
			liveTps = []*transport.ManagedTransport{legs[0].tp}
		}
		ts.liveLegs = live
		ts.liveTps = liveTps
		// Mirror in primary schedule as the Select() fallback.
		ts.schedule = append(ts.schedule[:0], live...)
		return
	}

	// Auto mode: weight by inverse latency
	weights := make([]int, n)
	maxLatency := 0.0
	latencyKnown := false

	for i := range legs {
		tp := legs[i].tp
		if tp == nil {
			weights[i] = 0
			continue
		}
		lat := tp.GetLatency()
		if lat > maxLatency {
			maxLatency = lat
		}
		if lat > 0 {
			latencyKnown = true
		}
	}

	if !latencyKnown {
		// No latency data: equal weights (pure round-robin)
		schedule := make([]int, 0, n)
		for i := range legs {
			tp := legs[i].tp
			if tp != nil && !tp.Closed() {
				schedule = append(schedule, i)
			}
		}
		if len(schedule) == 0 {
			schedule = []int{0}
		}
		ts.schedule = schedule
		return
	}

	// Compute weights as integer multiples
	for i := range legs {
		tp := legs[i].tp
		if tp == nil || tp.Closed() {
			weights[i] = 0
			continue
		}
		lat := tp.GetLatency()
		if lat <= 0 {
			// Unknown latency: assign median weight
			weights[i] = 1
		} else {
			// Weight = max_latency / this_latency, minimum 1
			w := max(int(maxLatency/lat), 1)
			weights[i] = w
		}
	}

	// Build selection schedule: transport i appears weights[i] times
	totalWeight := 0
	for _, w := range weights {
		totalWeight += w
	}

	if totalWeight == 0 {
		ts.schedule = []int{0}
		return
	}

	schedule := make([]int, 0, totalWeight)
	for i, w := range weights {
		for range w {
			schedule = append(schedule, i)
		}
	}

	ts.schedule = schedule
}

// Select returns the next transport index based on the weighted schedule.
// Thread-safe via atomic counter.
func (ts *transportSelector) Select() int {
	ts.mu.RLock()
	sched := ts.schedule
	ts.mu.RUnlock()

	if len(sched) == 0 {
		return 0
	}

	idx := ts.counter.Add(1) - 1
	return sched[idx%uint32(len(sched))] //nolint:gosec
}

// Len returns the schedule length (total weight).
func (ts *transportSelector) Len() int {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return len(ts.schedule)
}

// SelectForSize sends payloads over sizeThreshold on leg 0 and others round-robin on the
// rest. Other modes fall back to Select().
func (ts *transportSelector) SelectForSize(size int) int {
	ts.mu.RLock()
	mode := ts.mode
	threshold := ts.sizeThreshold
	smallSched := ts.smallLegSchedule
	ts.mu.RUnlock()

	if mode != WeightModeSizeThreshold {
		return ts.Select()
	}
	if size > threshold {
		return 0
	}
	if len(smallSched) == 0 {
		return 0
	}
	idx := ts.smallLegCounter.Add(1) - 1
	return smallSched[idx%uint32(len(smallSched))] //nolint:gosec
}

// SelectForPayload picks a leg from payload contents in the sticky, DSCP and adaptive
// modes. Pass nil if there are no bytes, which uses the schedule.
func (ts *transportSelector) SelectForPayload(p []byte) int {
	ts.mu.RLock()
	mode := ts.mode
	live := ts.liveLegs
	liveTps := ts.liveTps
	dscpThreshold := ts.dscpThreshold
	smallSched := ts.smallLegSchedule
	ts.mu.RUnlock()

	switch mode {
	case WeightModeSticky5Tuple:
		if len(live) == 0 {
			return 0
		}
		h := fiveTupleHash(p)
		return live[h%uint32(len(live))] //nolint:gosec
	case WeightModeLatencyAdaptive:
		return pickLowestLatency(live, liveTps)
	case WeightModeECF:
		return ts.SelectECF(len(p))
	case WeightModeOTIAS:
		return ts.SelectOTIAS(len(p))
	case WeightModeSTMS:
		return ts.SelectSTMS(len(p))
	case WeightModeDSCPPriority:
		if isIPv4DSCPGE(p, dscpThreshold) {
			return 0
		}
		if len(smallSched) == 0 {
			return 0
		}
		idx := ts.smallLegCounter.Add(1) - 1
		return smallSched[idx%uint32(len(smallSched))] //nolint:gosec
	case WeightModeSizeThreshold:
		return ts.SelectForSize(len(p))
	}
	return ts.Select()
}

// fiveTupleHash is an FNV-1a hash of the IPv4 5-tuple, or of the first 24 bytes for other
// payloads. Empty payloads hash to 0.
func fiveTupleHash(p []byte) uint32 {
	const fnvOffset = 2166136261
	const fnvPrime = 16777619
	h := uint32(fnvOffset)
	if len(p) >= 24 && p[0]>>4 == 4 {
		// Hashes IPs, ports and protocol in fixed order. The reverse direction hashes differently,
		// so each half of a flow gets its own leg.
		for _, b := range p[12:24] {
			h ^= uint32(b)
			h *= fnvPrime
		}
		h ^= uint32(p[9])
		h *= fnvPrime
		return h
	}
	// Fallback: hash the first 24 bytes (or fewer).
	n := min(len(p), 24)
	for i := range n {
		h ^= uint32(p[i])
		h *= fnvPrime
	}
	return h
}

// isIPv4DSCPGE reports whether p is IPv4 with DSCP >= threshold. Short or non-IPv4
// payloads return false.
func isIPv4DSCPGE(p []byte, threshold int) bool {
	if len(p) < 2 || p[0]>>4 != 4 {
		return false
	}
	dscp := int(p[1] >> 2)
	return dscp >= threshold
}

// SelectECF drains in-flight estimates, runs ecfPick and charges the chosen leg. It falls
// back to the schedule with no ECF state or no ready leg.
func (ts *transportSelector) SelectECF(size int) int {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if len(ts.ecfLegs) == 0 {
		return ts.scheduleIndexLocked()
	}
	ts.drainInflightLocked()

	idx := ecfPick(ts.ecfLegs, ts.ecfWaiting, &ts.ecfWaiting)
	if idx < 0 {
		return ts.scheduleIndexLocked()
	}
	ts.chargeInflightLocked(idx, size)
	return idx
}

// SelectOTIAS picks the ready leg with the soonest estimated arrival and charges it. It
// falls back to the schedule with no state or no ready leg.
func (ts *transportSelector) SelectOTIAS(size int) int {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if len(ts.ecfLegs) == 0 {
		return ts.scheduleIndexLocked()
	}
	ts.drainInflightLocked()

	idx := otiasPick(ts.ecfLegs)
	if idx < 0 {
		return ts.scheduleIndexLocked()
	}
	ts.chargeInflightLocked(idx, size)
	return idx
}

// SelectSTMS picks the fast leg while its window has room, else the soonest-arriving slower
// leg with room. It falls back to the schedule with no state or ready leg.
func (ts *transportSelector) SelectSTMS(size int) int {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if len(ts.ecfLegs) == 0 {
		return ts.scheduleIndexLocked()
	}
	ts.drainInflightLocked()

	idx := stmsPick(ts.ecfLegs)
	if idx < 0 {
		return ts.scheduleIndexLocked()
	}
	ts.chargeInflightLocked(idx, size)
	return idx
}

// drainInflightLocked drains each leg's in-flight estimate by rate*elapsed, as there is no
// per-leg ACK attribution. Caller holds ts.mu.
func (ts *transportSelector) drainInflightLocked() {
	now := time.Now().UnixNano()
	if ts.realInflight {
		// The mux feeds the REAL unacknowledged bytes per leg (SetInflight);
		// the rate model would only erode that truth between picks.
		ts.ecfLastNano = now
		return
	}
	if ts.ecfLastNano != 0 {
		dt := float64(now-ts.ecfLastNano) / float64(time.Second)
		if dt > 0 {
			for i := range ts.ecfLegs {
				ts.ecfLegs[i].inflightBytes -= ts.ecfLegs[i].rateBps * dt
				if ts.ecfLegs[i].inflightBytes < 0 {
					ts.ecfLegs[i].inflightBytes = 0
				}
			}
		}
	}
	ts.ecfLastNano = now
}

// chargeInflightLocked adds the frame to leg idx's in-flight estimate, using the default
// for a non-positive size. Caller holds ts.mu.
func (ts *transportSelector) chargeInflightLocked(idx, size int) {
	if size <= 0 {
		size = int(routersettings.EcfDefaultFrameBytes.Bytes())
	}
	ts.ecfLegs[idx].inflightBytes += float64(size)
}

// scheduleIndexLocked returns the next schedule-based leg index. Caller holds
// ts.mu (the atomic counter is still used so it stays consistent with Select()).
func (ts *transportSelector) scheduleIndexLocked() int {
	if len(ts.schedule) == 0 {
		return 0
	}
	idx := ts.counter.Add(1) - 1
	return ts.schedule[idx%uint32(len(ts.schedule))] //nolint:gosec
}

// ecfPick is ECF in filter form. It returns a leg or -1 if none is ready, and where full
// ECF would idle it sends on the fast leg so the send path never blocks.
func ecfPick(legs []ecfLegState, waiting bool, waitOut *bool) int {
	setWait := func(v bool) {
		if waitOut != nil {
			*waitOut = v
		}
	}

	// xf = ready leg with the smallest (positive) RTT. Ties and unknown-RTT
	// legs fall back to lowest index (leg 0 is the primary/fastest leg).
	xf := -1
	for i := range legs {
		if !legs[i].ready {
			continue
		}
		if xf < 0 || ecfBetterRTT(legs[i], legs[xf]) { //nolint:gosec // xf is a valid in-range leg index or <0
			xf = i
		}
	}
	if xf < 0 {
		return -1
	}

	// While the fast leg has capacity or unknown capacity, send on it.
	if !ecfSaturated(legs[xf]) {
		setWait(false)
		return xf
	}

	// Fast leg saturated: find the next-best ready leg that still has capacity
	// (xs). If none can take more, stay on xf (its transport queues the frame).
	xs := -1
	for i := range legs {
		if i == xf || !legs[i].ready || ecfSaturated(legs[i]) {
			continue
		}
		if xs < 0 || ecfBetterRTT(legs[i], legs[xs]) { //nolint:gosec // xs is a valid in-range leg index or <0
			xs = i
		}
	}
	if xs < 0 {
		setWait(false)
		return xf
	}

	// ECF hold-back: if the fast leg clears its backlog before the slow leg delivers one frame
	// (RTT plus jitter margin), hold on the fast leg.
	rttF, rttS := legs[xf].rttMs, legs[xs].rttMs
	// A cold fast leg drains against the probe budget, so its backlog counts and every
	// cold-start frame is not held on it.
	drain := legs[xf].cwndBytes
	if drain <= 0 {
		drain = float64(routersettings.EcfColdBootstrapBytes.Bytes())
	}
	n := 1.0
	if drain > 0 {
		n = 1 + legs[xf].inflightBytes/drain
	}
	d := legs[xf].jitterMs
	if legs[xs].jitterMs > d {
		d = legs[xs].jitterMs
	}
	hyst := 1.0
	if waiting {
		hyst = 1 + routersettings.EcfBeta.Ratio()
	}
	if n*rttF < hyst*(rttS+d) {
		// Fast leg wins the race: hold the frame on xf (filter variant — the
		// paper would idle here; latch waiting for hysteresis on the next pick).
		setWait(true)
		return xf
	}
	setWait(false)
	return xs
}

// ecfSaturated reports whether a leg has a full window of undelivered bytes. An unmeasured
// leg is bounded only by the probe budget below, so it gets measured.
func ecfSaturated(l ecfLegState) bool {
	// A leg with RTT far above its baseline is queueing, so treat it as full. This must come
	// before the cwnd check, since cwnd grows with RTT.
	if l.rttMinMs > 0 && l.rttMs > routersettings.EcfCongestRttFactor.Ratio()*l.rttMinMs {
		return true
	}
	if l.cwndBytes <= 0 {
		// An unmeasured leg gets only a probe budget, so cold start spreads across ready legs.
		return l.inflightBytes >= float64(routersettings.EcfColdBootstrapBytes.Bytes())
	}
	return l.inflightBytes >= l.cwndBytes
}

// ecfBetterRTT reports whether a is a lower-RTT fast-leg candidate than b. Unknown RTT (0)
// ranks worst.
func ecfBetterRTT(a, b ecfLegState) bool {
	if a.rttMs <= 0 {
		return false
	}
	if b.rttMs <= 0 {
		return true
	}
	return a.rttMs < b.rttMs
}

// pickLowestLatency returns the live leg with the smallest latency. Unknown (0) wins only
// when no leg has a measurement.
func pickLowestLatency(live []int, liveTps []*transport.ManagedTransport) int {
	if len(live) == 0 {
		return 0
	}
	bestIdx := live[0]
	bestLat := -1.0
	for i, tp := range liveTps {
		if tp == nil {
			continue
		}
		lat := tp.GetLatency()
		if lat <= 0 {
			continue
		}
		if bestLat < 0 || lat < bestLat {
			bestLat = lat
			bestIdx = live[i]
		}
	}
	return bestIdx
}

// SetInflight sets real unacked bytes per leg from the retx buffer. Once called, the
// rate-drain model is bypassed and this must run before every pick.
func (ts *transportSelector) SetInflight(bytes []int64) {
	ts.mu.Lock()
	ts.realInflight = true
	for i := range bytes {
		if i < len(ts.ecfLegs) {
			ts.ecfLegs[i].inflightBytes = float64(bytes[i])
		}
	}
	ts.mu.Unlock()
}

// AllReadySaturated reports whether every ready leg is at its window. It is false for one
// ready leg or non-predictive modes, since parking a lone leg only costs throughput.
func (ts *transportSelector) AllReadySaturated() bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if !ts.realInflight {
		return false // no real in-flight fed yet: nothing to judge against
	}
	ready := 0
	for i := range ts.ecfLegs {
		if !ts.ecfLegs[i].ready {
			continue
		}
		ready++
		if !ecfSaturated(ts.ecfLegs[i]) {
			return false
		}
	}
	return ready > 1
}

// LegWindow returns leg i's in-flight estimate and window in bytes (0, 0 when
// the leg is unknown to the predictive state).
func (ts *transportSelector) LegWindow(i int) (inflight, window float64) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if i < 0 || i >= len(ts.ecfLegs) {
		return 0, 0
	}
	return ts.ecfLegs[i].inflightBytes, ts.ecfLegs[i].cwndBytes
}

// Saturated reports whether leg i is at its send window (real in-flight fed
// and at or past the window). Unknown legs are never saturated.
func (ts *transportSelector) Saturated(i int) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if !ts.realInflight || i < 0 || i >= len(ts.ecfLegs) {
		return false
	}
	return ecfSaturated(ts.ecfLegs[i])
}

// FirstUnsaturated returns the lowest-index ready leg with room under its
// send window, or -1 when every ready leg is saturated (or none is known).
func (ts *transportSelector) FirstUnsaturated() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if !ts.realInflight {
		return -1
	}
	for i := range ts.ecfLegs {
		if ts.ecfLegs[i].ready && !ecfSaturated(ts.ecfLegs[i]) {
			return i
		}
	}
	return -1
}

// ExplicitWeights returns a copy of the operator weights for reporting, or nil if none were
// set.
func (ts *transportSelector) ExplicitWeights() []float64 {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	if len(ts.explicitWeights) == 0 {
		return nil
	}
	return append([]float64(nil), ts.explicitWeights...)
}

// explicitWeightRatioMax bounds the slots of the heaviest leg for each slot of
// the lightest one.
const explicitWeightRatioMax = 1000
