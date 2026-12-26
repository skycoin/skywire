// Package preset pkg/router/policy/preset/tick.go c2-net-routing
//
// Stateful on_tick controllers for the adaptive presets, with state on an Engine value, so
// each instance is independent.
package preset

import (
	"cmp"
	"slices"
	"strings"
	"sync/atomic"
)

// Engine holds the smoothing and probe state of one route group's controllers. Not safe for
// concurrent use, since the router serializes on_tick.
type Engine struct {
	// latency-adaptive
	latAdaptEWMA map[string]float64
	latAdaptSeen map[string]bool

	// elastic-mux
	elasticPrevRecv       map[string]uint64
	elasticSeen           map[string]bool
	elasticThroughputEWMA float64
	elasticPeak           float64
	elasticIdleCount      int
	elasticSeeded         bool

	// probe-and-prune
	probeEWMA     map[string]float64
	probeSeen     map[string]bool
	probeAliveIdx map[string]int
	prevKnownTIDs map[string]bool
	probeTID      string
	probeAge      int
	probePending  bool

	// adaptive (composite)
	adaptLatEWMA        map[string]float64
	adaptPrevRecv       map[string]uint64
	adaptSeen           map[string]bool
	adaptAliveIdx       map[string]int
	adaptThroughputEWMA float64
	adaptPeak           float64
	adaptSeeded         bool
	adaptIdleCount      int
	adaptTarget         int
	// Forward sizing from SentBytes, the mirror of the reverse machine. It stays dormant while
	// SentBytes never advances.
	adaptPrevSent          map[string]uint64
	adaptFwdThroughputEWMA float64
	adaptFwdPeak           float64
	adaptFwdSeeded         bool
	adaptFwdIdleCount      int
	adaptFwdTarget         int
	adaptFwdSatTicks       int
	// health + anti-churn state
	adaptCooldown   int                // ticks to hold the active set steady after a reshape
	adaptSatTicks   int                // consecutive saturated ticks (grow only on a sustained signal)
	adaptUnhealthy  map[string]int     // per-active-leg consecutive gross-outlier-latency ticks
	adaptStall      map[string]int     // per-active-leg consecutive low/no-throughput ticks under load
	adaptRecvRate   map[string]float64 // per-active-leg EWMA recv byte-rate (throughput signal)
	adaptPrimaryBad int                // consecutive ticks the PRIMARY (leg 0) reads as a gross outlier while a healthy alternative is active

	// ledbat (delay-based scavenger)
	ledbatEWMA map[string]float64 // per-leg EWMA-smoothed one-way-ish delay (ms)
	ledbatBase map[string]float64 // per-leg base (running-min smoothed) delay (ms)
	ledbatSeen map[string]bool    // transport_ids present this tick (for GC)

	// coupled (MPTCP-style coupled congestion control)
	coupledLatEWMA         map[string]float64 // per-leg smoothed latency (worst-leg tiebreak)
	coupledPrevRetransmits map[string]uint64  // per-leg last-tick retransmit counter (loss delta)
	coupledPrevSent        map[string]uint64  // per-leg last-tick sent bytes (packet-normalize loss)
	coupledSeen            map[string]bool    // transport_ids present this tick (stale-state GC)
	coupledCooldown        int                // ticks held steady after a grow/shed (anti-churn)
}

// New returns an initialized Engine. In the wasm bundle call it at runtime, since TinyGo's
// interp pass can leave maps nil from a package-var initializer.
func New() *Engine {
	return &Engine{
		latAdaptEWMA:    map[string]float64{},
		latAdaptSeen:    map[string]bool{},
		elasticPrevRecv: map[string]uint64{},
		elasticSeen:     map[string]bool{},
		probeEWMA:       map[string]float64{},
		probeSeen:       map[string]bool{},
		probeAliveIdx:   map[string]int{},
		prevKnownTIDs:   map[string]bool{},
		adaptLatEWMA:    map[string]float64{},
		adaptPrevRecv:   map[string]uint64{},
		adaptPrevSent:   map[string]uint64{},
		adaptSeen:       map[string]bool{},
		adaptAliveIdx:   map[string]int{},
		adaptUnhealthy:  map[string]int{},
		adaptStall:      map[string]int{},
		adaptRecvRate:   map[string]float64{},
		adaptTarget:     AdaptRevActive(),
		adaptFwdTarget:  adaptFwdActive,
		ledbatEWMA:      map[string]float64{},
		ledbatBase:      map[string]float64{},
		ledbatSeen:      map[string]bool{},

		coupledLatEWMA:         map[string]float64{},
		coupledPrevRetransmits: map[string]uint64{},
		coupledPrevSent:        map[string]uint64{},
		coupledSeen:            map[string]bool{},
	}
}

// OnTick dispatches to the preset's tick controller. Presets without one return a zero
// action.
func (e *Engine) OnTick(name string, legs []LegInfo) RotationAction {
	switch name {
	case "rotating-bw":
		return e.tickRotatingBW(legs)
	case "latency-adaptive":
		return e.tickLatencyAdaptive(legs)
	case "elastic-mux":
		return e.tickElasticMux(legs)
	case "probe-and-prune":
		return e.tickProbeAndPrune(legs)
	case "coupled":
		return e.tickCoupled(legs)
	case "adaptive":
		return e.tickAdaptive(legs)
	case "ledbat":
		return e.tickLedbat(legs)
	default:
		return RotationAction{}
	}
}

// --- shared no-dip controller helpers ---

// nodipStandbyMax caps the warm-standby pool a shed/park may hold before it
// falls back to a real teardown.
const nodipStandbyMax = 2

// legSets is the per-tick active/standby partition of a route group's legs.
type legSets struct {
	activeCount  int
	standbyCount int
	oldestActive int
	promotable   int
}

// classifyLegs partitions the leg snapshot into active/standby counts and the
// two indices the controllers act on.
func classifyLegs(legs []LegInfo) legSets {
	s := legSets{oldestActive: -1, promotable: -1}
	for _, l := range legs {
		if !l.Alive {
			continue
		}
		if l.Standby {
			s.standbyCount++
			if s.promotable == -1 || l.Index < s.promotable {
				s.promotable = l.Index
			}
			continue
		}
		s.activeCount++
		if s.oldestActive == -1 || l.Index < s.oldestActive {
			s.oldestActive = l.Index
		}
	}
	return s
}

// growActive raises the active width by one with no setup dip when a warm
// spare is parked; otherwise requests a genuinely fresh leg.
func growActive(s legSets) RotationAction {
	if s.promotable >= 0 {
		return RotationAction{PromoteFromStandby: []int{s.promotable}}
	}
	return RotationAction{AddLeg: true}
}

// swapActive evicts leg idx and fills its slot from the warm reserve in the
// same tick (hot-swap); parks idx alone when no spare is available.
func swapActive(s legSets, idx int) RotationAction {
	if s.promotable >= 0 {
		return RotationAction{
			PromoteFromStandby: []int{s.promotable},
			DemoteToStandby:    []int{idx},
		}
	}
	return RotationAction{DemoteToStandby: []int{idx}}
}

// shedActive removes leg idx from the active set with no capacity dip while the
// pool has room, else tears it down.
func shedActive(s legSets, idx int) RotationAction {
	if s.standbyCount < nodipStandbyMax {
		return RotationAction{DemoteToStandby: []int{idx}}
	}
	return RotationAction{DropLegs: []int{idx}}
}

// --- rotating-bw ---

func (e *Engine) tickRotatingBW(legs []LegInfo) RotationAction {
	var relAct, relSb, fragAct, fragSb []int
	for _, l := range legs {
		if !l.Alive {
			continue
		}
		rel := reliableMuxKind(l.Kind)
		switch {
		case l.Standby && rel:
			relSb = append(relSb, l.Index)
		case l.Standby:
			fragSb = append(fragSb, l.Index)
		case rel:
			relAct = append(relAct, l.Index)
		default:
			fragAct = append(fragAct, l.Index)
		}
	}
	active := len(relAct) + len(fragAct)
	alive := active + len(relSb) + len(fragSb)
	if alive == 0 {
		return RotationAction{}
	}
	lo := func(s []int) int {
		m := s[0]
		for _, v := range s {
			if v < m {
				m = v
			}
		}
		return m
	}
	hi := func(s []int) int {
		m := s[0]
		for _, v := range s {
			if v > m {
				m = v
			}
		}
		return m
	}

	switch {
	case len(relAct) >= 1 && len(fragAct) > 0:
		return RotationAction{DemoteToStandby: []int{hi(fragAct)}}
	case len(fragAct) > 0 && len(relSb) > 0:
		return RotationAction{PromoteFromStandby: []int{lo(relSb)}, DemoteToStandby: []int{hi(fragAct)}}
	case len(relAct) < targetMux && len(relSb) > 0:
		return RotationAction{PromoteFromStandby: []int{lo(relSb)}}
	case len(relAct) == 0 && len(fragAct) == 0 && len(fragSb) > 0:
		return RotationAction{PromoteFromStandby: []int{lo(fragSb)}}
	case len(relAct) > targetMux:
		return RotationAction{DemoteToStandby: []int{hi(relAct)}}
	case len(fragAct) == 0 && len(relSb) > 0 && len(relAct) > 0:
		return RotationAction{PromoteFromStandby: []int{lo(relSb)}, DemoteToStandby: []int{lo(relAct)}}
	default:
		return RotationAction{}
	}
}

// --- latency-adaptive ---

const latAdaptAlpha = 0.3

func (e *Engine) tickLatencyAdaptive(legs []LegInfo) RotationAction {
	const targetMux = 4

	for k := range e.latAdaptSeen {
		delete(e.latAdaptSeen, k)
	}
	for _, l := range legs {
		tid := l.TransportID
		if tid == "" {
			continue
		}
		e.latAdaptSeen[tid] = true
		if l.Alive && l.LatencyMs > 0 {
			sample := float64(l.LatencyMs)
			if prev, ok := e.latAdaptEWMA[tid]; ok {
				e.latAdaptEWMA[tid] = latAdaptAlpha*sample + (1-latAdaptAlpha)*prev
			} else {
				e.latAdaptEWMA[tid] = sample
			}
		}
	}
	for tid := range e.latAdaptEWMA {
		if !e.latAdaptSeen[tid] {
			delete(e.latAdaptEWMA, tid)
		}
	}

	sets := classifyLegs(legs)
	worstIdx := -1
	worstSmoothed := -1.0
	var smoothed []float64
	for _, l := range legs {
		if !l.Alive || l.Standby {
			continue
		}
		sm, ok := e.latAdaptEWMA[l.TransportID]
		if !ok {
			continue
		}
		smoothed = append(smoothed, sm)
		if sm > worstSmoothed {
			worstSmoothed = sm
			worstIdx = l.Index
		}
	}
	if sets.activeCount < targetMux {
		return growActive(sets)
	}
	if sets.activeCount > targetMux {
		return shedActive(sets, sets.oldestActive)
	}
	if len(smoothed) < 2 || worstIdx < 0 || worstSmoothed <= 0 {
		return RotationAction{}
	}

	slices.Sort(smoothed)
	median := medianSorted(smoothed)

	if median > 0 && worstSmoothed >= 1.5*median {
		return swapActive(sets, worstIdx)
	}
	return RotationAction{}
}

// --- elastic-mux ---

const (
	elasticFloor     = 2
	elasticCap       = 6
	elasticAlpha     = 0.3
	elasticPeakDecay = 0.98
)

func (e *Engine) tickElasticMux(legs []LegInfo) RotationAction {
	for k := range e.elasticSeen {
		delete(e.elasticSeen, k)
	}
	var rawTotal float64
	sets := classifyLegs(legs)
	for _, l := range legs {
		if !l.Alive {
			continue
		}
		tid := l.TransportID
		if tid == "" {
			continue
		}
		e.elasticSeen[tid] = true
		if prev, ok := e.elasticPrevRecv[tid]; ok && l.RecvBytes >= prev && !l.Standby {
			rawTotal += float64(l.RecvBytes - prev)
		}
		e.elasticPrevRecv[tid] = l.RecvBytes
	}
	for tid := range e.elasticPrevRecv {
		if !e.elasticSeen[tid] {
			delete(e.elasticPrevRecv, tid)
		}
	}
	if sets.activeCount == 0 {
		if sets.promotable >= 0 {
			return growActive(sets)
		}
		return RotationAction{}
	}

	if !e.elasticSeeded {
		if rawTotal > 0 {
			e.elasticThroughputEWMA = rawTotal
			e.elasticPeak = rawTotal
			e.elasticSeeded = true
		}
		return RotationAction{}
	}
	e.elasticThroughputEWMA = elasticAlpha*rawTotal + (1-elasticAlpha)*e.elasticThroughputEWMA
	e.elasticPeak *= elasticPeakDecay
	if e.elasticThroughputEWMA > e.elasticPeak {
		e.elasticPeak = e.elasticThroughputEWMA
	}
	if e.elasticPeak <= 0 {
		return RotationAction{}
	}

	smoothed := e.elasticThroughputEWMA
	if smoothed < 0.25*e.elasticPeak {
		e.elasticIdleCount++
	} else {
		e.elasticIdleCount = 0
	}

	if smoothed >= 0.80*e.elasticPeak && sets.activeCount < elasticCap {
		return growActive(sets)
	}
	if e.elasticIdleCount >= 2 && sets.activeCount > elasticFloor {
		e.elasticIdleCount = 0
		return shedActive(sets, sets.oldestActive)
	}
	return RotationAction{}
}

// --- probe-and-prune ---

const (
	probeTarget       = 3
	probeObserveTicks = 3
	probeAlpha        = 0.3
)

func (e *Engine) tickProbeAndPrune(legs []LegInfo) RotationAction {
	for k := range e.probeSeen {
		delete(e.probeSeen, k)
	}
	for k := range e.probeAliveIdx {
		delete(e.probeAliveIdx, k)
	}
	sets := classifyLegs(legs)
	activeCount := 0
	for _, l := range legs {
		tid := l.TransportID
		if tid == "" {
			continue
		}
		e.probeSeen[tid] = true
		if !l.Alive {
			continue
		}
		if l.LatencyMs > 0 {
			sample := float64(l.LatencyMs)
			if prev, ok := e.probeEWMA[tid]; ok {
				e.probeEWMA[tid] = probeAlpha*sample + (1-probeAlpha)*prev
			} else {
				e.probeEWMA[tid] = sample
			}
		}
		if l.Standby {
			continue
		}
		activeCount++
		e.probeAliveIdx[tid] = l.Index
	}
	for tid := range e.probeEWMA {
		if !e.probeSeen[tid] {
			delete(e.probeEWMA, tid)
		}
	}

	if e.probePending {
		e.probePending = false
		for tid := range e.probeAliveIdx {
			if !e.prevKnownTIDs[tid] {
				e.probeTID = tid
				e.probeAge = 0
				break
			}
		}
	}

	if e.probeTID != "" {
		idx, alive := e.probeAliveIdx[e.probeTID]
		if !alive {
			e.probeTID = ""
			e.probeAge = 0
			return RotationAction{}
		}
		e.probeAge++
		if e.probeAge < probeObserveTicks {
			return RotationAction{}
		}
		probeSm, okProbe := e.probeEWMA[e.probeTID]
		worstIdx := -1
		worstSm := -1.0
		for tid, i := range e.probeAliveIdx {
			if tid == e.probeTID {
				continue
			}
			sm, ok := e.probeEWMA[tid]
			if !ok {
				continue
			}
			if sm > worstSm {
				worstSm = sm
				worstIdx = i
			}
		}
		if !okProbe || worstIdx < 0 {
			return RotationAction{}
		}
		e.probeTID = ""
		if probeSm < worstSm {
			return shedActive(sets, worstIdx)
		}
		return RotationAction{DropLegs: []int{idx}}
	}

	if !e.probePending && activeCount == probeTarget {
		for k := range e.prevKnownTIDs {
			delete(e.prevKnownTIDs, k)
		}
		for tid := range e.probeAliveIdx {
			e.prevKnownTIDs[tid] = true
		}
		e.probePending = true
		return RotationAction{AddLeg: true}
	}
	return RotationAction{}
}

// --- adaptive (composite) ---

const (
	// adaptFwdActive is the steady forward leg count. It widens with AddForwardLeg under upload
	// saturation and collapses when idle.
	adaptFwdActive = 1
	adaptAlpha     = 0.3
	adaptPeakDecay = 0.98
	// adaptStandbyMin is the warm spares load may never drain. The pool size above it,
	// adaptStandbyMax, is runtime tunable and left large on purpose (#4325).
	adaptStandbyMin = 1
	// Health and anti-churn limits. A latency or low-throughput outlier must persist
	// adaptHysteresis ticks, and a cooldown follows each reshape.
	adaptLatCeilingMs          = 1500
	adaptOutlierMult           = 3.0
	adaptHysteresis            = 3
	adaptReshapeCooldown       = 3
	adaptThroughputOutlierFrac = 0.25
)

// Adaptive widths, atomics since the RPC retunes them live. The wasm guest gets them through
// the input wire (#4325).
var (
	adaptRevActiveV  atomic.Int64
	adaptCapV        atomic.Int64
	adaptStandbyMaxV atomic.Int64
)

func init() {
	// The download floor is 2, since one active leg over-subscribes the reorder frontier under
	// bulk load and wedges the transfer.
	adaptRevActiveV.Store(2)
	adaptCapV.Store(8)
	adaptStandbyMaxV.Store(512)
}

// AdaptRevActive returns the current steady active reverse width (the floor).
func AdaptRevActive() int { return int(adaptRevActiveV.Load()) }

// AdaptCap returns the current hard ceiling on active mux width.
func AdaptCap() int { return int(adaptCapV.Load()) }

// AdaptStandbyMax returns the warm standby pool size.
func AdaptStandbyMax() int { return int(adaptStandbyMaxV.Load()) }

// SetAdaptRevActive sets the steady active reverse width, clamped to [1, AdaptCap()].
func SetAdaptRevActive(n int) int {
	if n < 1 {
		n = 1
	}
	if cap := AdaptCap(); n > cap {
		n = cap
	}
	adaptRevActiveV.Store(int64(n))
	return n
}

// SetAdaptCap sets the active width ceiling, clamped to [1, AdaptStandbyMax()], pulling
// adaptRevActive down if needed.
func SetAdaptCap(n int) int {
	if n < 1 {
		n = 1
	}
	if max := AdaptStandbyMax(); n > max {
		n = max
	}
	adaptCapV.Store(int64(n))
	if AdaptRevActive() > n {
		adaptRevActiveV.Store(int64(n))
	}
	return n
}

// SetAdaptStandbyMax sets the warm standby pool size (>= 1), pulling the cap and rev-active
// down if needed.
func SetAdaptStandbyMax(n int) int {
	if n < 1 {
		n = 1
	}
	adaptStandbyMaxV.Store(int64(n))
	if AdaptCap() > n {
		SetAdaptCap(n)
	}
	return n
}

// ApplyOverrideTunables applies adapt_standby_max, adapt_cap then adapt_rev_active to the
// process-global atomics. It reports whether any applied.
func ApplyOverrideTunables(overrides map[string]string) bool {
	if len(overrides) == 0 {
		return false
	}
	applied := false
	if n, ok := atoiPositive(overrides["adapt_standby_max"]); ok {
		SetAdaptStandbyMax(n)
		applied = true
	}
	if n, ok := atoiPositive(overrides["adapt_cap"]); ok {
		SetAdaptCap(n)
		applied = true
	}
	if n, ok := atoiPositive(overrides["adapt_rev_active"]); ok {
		SetAdaptRevActive(n)
		applied = true
	}
	return applied
}

// atoiPositive parses a positive integer without strconv, which the wasm guest does not
// otherwise need.
func atoiPositive(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	if n < 1 {
		return 0, false
	}
	return n, true
}

func (e *Engine) tickAdaptive(legs []LegInfo) RotationAction {
	// Snapshot the widths once per tick, since the RPC can retune them mid-tick.
	adaptCap := AdaptCap()
	adaptRevActive := AdaptRevActive()
	adaptStandbyMax := AdaptStandbyMax()
	for k := range e.adaptSeen {
		delete(e.adaptSeen, k)
	}
	for k := range e.adaptAliveIdx {
		delete(e.adaptAliveIdx, k)
	}
	var rawTotal float64
	var rawSent float64
	aliveCount := 0
	// nonDLActive counts active legs not carrying download (Direct != Flipped), kept out of the
	// download budget. It is 0 for symmetric groups.
	nonDLActive := 0
	standbyCount := 0
	newestAliveIdx := -1
	promotableIdx := -1
	movedRecv := make(map[string]bool)
	for _, l := range legs {
		tid := l.TransportID
		if tid != "" {
			e.adaptSeen[tid] = true
		}
		if !l.Alive {
			continue
		}
		if l.Standby {
			standbyCount++
			if promotableIdx == -1 || l.Index < promotableIdx {
				promotableIdx = l.Index
			}
			continue
		}
		aliveCount++
		if l.Direct != l.Flipped {
			nonDLActive++
		}
		if l.Index > newestAliveIdx {
			newestAliveIdx = l.Index
		}
		if tid == "" {
			continue
		}
		e.adaptAliveIdx[tid] = l.Index
		if l.LatencyMs > 0 {
			sample := float64(l.LatencyMs)
			if prev, ok := e.adaptLatEWMA[tid]; ok {
				e.adaptLatEWMA[tid] = adaptAlpha*sample + (1-adaptAlpha)*prev
			} else {
				e.adaptLatEWMA[tid] = sample
			}
		}
		if prev, ok := e.adaptPrevRecv[tid]; ok {
			if l.RecvBytes > prev {
				d := float64(l.RecvBytes - prev)
				rawTotal += d
				movedRecv[tid] = true
				// Smoothed per-leg recv rate, for the low-throughput gate.
				if r, ok := e.adaptRecvRate[tid]; ok {
					e.adaptRecvRate[tid] = adaptAlpha*d + (1-adaptAlpha)*r
				} else {
					e.adaptRecvRate[tid] = d
				}
			} else if r, ok := e.adaptRecvRate[tid]; ok {
				// No traffic this tick: decay toward zero so a leg that STOPS
				// delivering falls below the active median and is caught.
				e.adaptRecvRate[tid] = (1 - adaptAlpha) * r
			}
		}
		e.adaptPrevRecv[tid] = l.RecvBytes
		// Forward (upload) throughput — the SentBytes mirror of the RecvBytes
		// accumulation above. Feeds the independent forward sizing machine.
		if prev, ok := e.adaptPrevSent[tid]; ok && l.SentBytes > prev {
			rawSent += float64(l.SentBytes - prev)
		}
		e.adaptPrevSent[tid] = l.SentBytes
	}
	for tid := range e.adaptLatEWMA {
		if !e.adaptSeen[tid] {
			delete(e.adaptLatEWMA, tid)
		}
	}
	for tid := range e.adaptPrevRecv {
		if !e.adaptSeen[tid] {
			delete(e.adaptPrevRecv, tid)
		}
	}
	for tid := range e.adaptRecvRate {
		if !e.adaptSeen[tid] {
			delete(e.adaptRecvRate, tid)
		}
	}
	for tid := range e.adaptPrevSent {
		if !e.adaptSeen[tid] {
			delete(e.adaptPrevSent, tid)
		}
	}

	saturated, idle := false, false
	if !e.adaptSeeded {
		if rawTotal > 0 {
			e.adaptThroughputEWMA = rawTotal
			e.adaptPeak = rawTotal
			e.adaptSeeded = true
		}
	} else {
		e.adaptThroughputEWMA = adaptAlpha*rawTotal + (1-adaptAlpha)*e.adaptThroughputEWMA
		e.adaptPeak *= adaptPeakDecay
		if e.adaptThroughputEWMA > e.adaptPeak {
			e.adaptPeak = e.adaptThroughputEWMA
		}
		if e.adaptPeak > 0 {
			saturated = e.adaptThroughputEWMA >= 0.80*e.adaptPeak
			idle = e.adaptThroughputEWMA < 0.25*e.adaptPeak
		}
	}
	if idle {
		e.adaptIdleCount++
	} else {
		e.adaptIdleCount = 0
	}

	// Forward saturation and idle from SentBytes. Dormant while SentBytes is flat.
	fwdSaturated, fwdIdle := false, false
	if !e.adaptFwdSeeded {
		if rawSent > 0 {
			e.adaptFwdThroughputEWMA = rawSent
			e.adaptFwdPeak = rawSent
			e.adaptFwdSeeded = true
		}
	} else {
		e.adaptFwdThroughputEWMA = adaptAlpha*rawSent + (1-adaptAlpha)*e.adaptFwdThroughputEWMA
		e.adaptFwdPeak *= adaptPeakDecay
		if e.adaptFwdThroughputEWMA > e.adaptFwdPeak {
			e.adaptFwdPeak = e.adaptFwdThroughputEWMA
		}
		if e.adaptFwdPeak > 0 {
			fwdSaturated = e.adaptFwdThroughputEWMA >= 0.80*e.adaptFwdPeak
			fwdIdle = e.adaptFwdThroughputEWMA < 0.25*e.adaptFwdPeak
		}
	}
	if fwdIdle {
		e.adaptFwdIdleCount++
	} else {
		e.adaptFwdIdleCount = 0
	}

	// Hold the set for a few ticks after a reshape, which disrupts in-flight flows.
	if e.adaptCooldown > 0 {
		e.adaptCooldown--
	}
	// Sustained-saturation streak — grow only on a multi-tick signal, not a blip.
	if saturated {
		e.adaptSatTicks++
	} else {
		e.adaptSatTicks = 0
	}
	// Forward sustained-saturation streak (upload analog).
	if fwdSaturated {
		e.adaptFwdSatTicks++
	} else {
		e.adaptFwdSatTicks = 0
	}

	// Find unhealthy legs (never leg 0), latency outliers or silent under load for
	// adaptHysteresis ticks.
	var activeSm []float64
	var activeRates []float64
	for _, l := range legs {
		if !l.Alive || l.Standby {
			continue
		}
		if sm, ok := e.adaptLatEWMA[l.TransportID]; ok && sm > 0 {
			activeSm = append(activeSm, sm)
		}
		if r, ok := e.adaptRecvRate[l.TransportID]; ok && r > 0 {
			activeRates = append(activeRates, r)
		}
	}
	activeMedian := 0.0
	if len(activeSm) > 0 {
		slices.Sort(activeSm)
		activeMedian = medianSorted(activeSm)
	}
	// Active median recv rate, meaningful only with at least 2 samples.
	activeMedianRate := 0.0
	if len(activeRates) >= 2 {
		slices.Sort(activeRates)
		activeMedianRate = medianSorted(activeRates)
	}
	groupLoaded := rawTotal > 0
	unhealthyIdx := -1
	unhealthyTID := ""
	var unhealthyHops []string
	for _, l := range legs {
		if !l.Alive || l.Standby || l.Index == 0 || l.TransportID == "" {
			continue
		}
		tid := l.TransportID
		if legUnhealthyLat(e.adaptLatEWMA[tid], activeMedian) {
			e.adaptUnhealthy[tid]++
		} else {
			delete(e.adaptUnhealthy, tid)
		}
		if groupLoaded && (!movedRecv[tid] || legLowThroughput(e.adaptRecvRate[tid], activeMedianRate)) {
			e.adaptStall[tid]++
		} else {
			delete(e.adaptStall, tid)
		}
		if unhealthyIdx == -1 && (e.adaptUnhealthy[tid] >= adaptHysteresis || e.adaptStall[tid] >= adaptHysteresis) {
			unhealthyIdx = l.Index
			unhealthyTID = tid
			unhealthyHops = l.Hops
		}
	}
	for tid := range e.adaptUnhealthy {
		if !e.adaptSeen[tid] {
			delete(e.adaptUnhealthy, tid)
		}
	}
	for tid := range e.adaptStall {
		if !e.adaptSeen[tid] {
			delete(e.adaptStall, tid)
		}
	}

	// Judge leg 0 too, which the rules above never touch, and act only when a healthy active
	// alternative exists.
	primaryBad := false
	healthyAltExists := false
	for _, l := range legs {
		if !l.Alive || l.Standby || l.TransportID == "" {
			continue
		}
		bad := legUnhealthyLat(e.adaptLatEWMA[l.TransportID], activeMedian) ||
			(groupLoaded && legLowThroughput(e.adaptRecvRate[l.TransportID], activeMedianRate))
		if l.Index == 0 {
			primaryBad = bad
		} else if !bad {
			healthyAltExists = true
		}
	}
	if primaryBad && healthyAltExists {
		e.adaptPrimaryBad++
	} else {
		e.adaptPrimaryBad = 0
	}

	// healthyPromotable is the fastest healthy measured standby, else the lowest-index
	// unmeasured one.
	healthyPromotable := -1 // fastest measured-healthy standby
	healthyPromLat := 0.0   // its latency (for the running min)
	healthyUnknown := -1    // lowest-index healthy standby with no latency yet
	for _, l := range legs {
		if !l.Alive || !l.Standby {
			continue
		}
		if legUnhealthyLat(float64(l.LatencyMs), activeMedian) {
			continue
		}
		lat := float64(l.LatencyMs)
		if lat <= 0 {
			if healthyUnknown == -1 || l.Index < healthyUnknown {
				healthyUnknown = l.Index
			}
			continue
		}
		if healthyPromotable == -1 || lat < healthyPromLat {
			healthyPromotable = l.Index
			healthyPromLat = lat
		}
	}
	if healthyPromotable == -1 {
		healthyPromotable = healthyUnknown
	}

	// desiredActive adds nonDLActive and forward growth to the download target. Without
	// nonDLActive no download leg is ever promoted.
	forwardExtra := e.adaptFwdTarget - adaptFwdActive
	// Apply the download floor every tick, or a raised floor never takes effect under load and a
	// lone leg wedges the transfer.
	if e.adaptTarget < adaptRevActive {
		e.adaptTarget = adaptRevActive
	}
	desiredActive := min(e.adaptTarget+forwardExtra+nonDLActive, adaptCap)

	// (0) No active legs — bring one up, preferring a healthy warm spare.
	if aliveCount == 0 {
		if healthyPromotable >= 0 {
			return RotationAction{PromoteFromStandby: []int{healthyPromotable}}
		}
		if promotableIdx >= 0 {
			return RotationAction{PromoteFromStandby: []int{promotableIdx}}
		}
		return RotationAction{AddLeg: true}
	}

	// (1) Drop recovery, ignoring the cooldown. Promote a healthy spare and dial a replacement.
	if aliveCount < desiredActive {
		if healthyPromotable >= 0 {
			return RotationAction{PromoteFromStandby: []int{healthyPromotable}, AddLeg: true}
		}
		return RotationAction{AddLeg: true}
	}

	// (1b) Shed standby above adaptStandbyMax, slowest first, since parking only adds. It runs
	// after drop recovery and ignores the cooldown.
	if standbyCount > adaptStandbyMax {
		type stbyLeg struct {
			idx int
			lat float64
		}
		var stby []stbyLeg
		for _, l := range legs {
			if !l.Alive || !l.Standby || l.Index == 0 {
				continue
			}
			lat := e.adaptLatEWMA[l.TransportID]
			if lat <= 0 {
				lat = float64(l.LatencyMs)
			}
			if lat <= 0 {
				lat = adaptLatCeilingMs // unknown → drop first
			}
			stby = append(stby, stbyLeg{l.Index, lat})
		}
		slices.SortFunc(stby, func(a, b stbyLeg) int {
			return cmp.Compare(b.lat, a.lat)
		})
		surplus := min(standbyCount-adaptStandbyMax, len(stby))
		if surplus > 0 {
			drop := make([]int, surplus)
			for i := range surplus {
				drop[i] = stby[i].idx
			}
			e.adaptCooldown = adaptReshapeCooldown
			return RotationAction{DropLegs: drop}
		}
	}

	// (2) Evict a sustained unhealthy leg, never leg 0 or the last one. Swap in a spare, else
	// park or drop it.
	if unhealthyIdx > 0 && aliveCount > 1 {
		e.adaptCooldown = adaptReshapeCooldown
		delete(e.adaptUnhealthy, unhealthyTID)
		delete(e.adaptStall, unhealthyTID)
		if healthyPromotable >= 0 {
			return RotationAction{PromoteFromStandby: []int{healthyPromotable}, DemoteToStandby: []int{unhealthyIdx}}
		}
		if standbyCount < adaptStandbyMax {
			return RotationAction{DemoteToStandby: []int{unhealthyIdx}}
		}
		return RotationAction{DropLegs: []int{unhealthyIdx}, ExcludeHops: unhealthyHops}
	}

	// (2.5) Leg 0 cannot be parked, so drop a sustained bad primary. The router resends its
	// in-flight window and promotes the next leg.
	if e.adaptPrimaryBad >= adaptHysteresis && aliveCount > 1 {
		e.adaptPrimaryBad = 0
		e.adaptCooldown = adaptReshapeCooldown
		return RotationAction{DropLegs: []int{0}}
	}

	// Under cooldown, hold the set steady (anti-churn) — no optimization reshape.
	if e.adaptCooldown > 0 {
		return RotationAction{}
	}

	// (3) Park all surplus at once, slowest first. Legs are born active, so always cap at
	// adaptCap and go down to desiredActive only when idle.
	parkFloor := desiredActive
	if (saturated || fwdSaturated) && parkFloor < adaptCap {
		parkFloor = adaptCap
	}
	if aliveCount > parkFloor && standbyCount < adaptStandbyMax && newestAliveIdx > 0 {
		// Rank active legs except leg 0, slowest first, with unmeasured ones as slowest.
		type actLeg struct {
			idx int
			lat float64
		}
		var act []actLeg
		for _, l := range legs {
			if !l.Alive || l.Standby || l.Index == 0 {
				continue
			}
			lat := e.adaptLatEWMA[l.TransportID]
			if lat <= 0 {
				lat = float64(l.LatencyMs)
			}
			if lat <= 0 {
				lat = adaptLatCeilingMs // unknown → park first
			}
			act = append(act, actLeg{l.Index, lat})
		}
		slices.SortFunc(act, func(a, b actLeg) int {
			return cmp.Compare(b.lat, a.lat)
		})
		surplus := aliveCount - parkFloor
		if room := adaptStandbyMax - standbyCount; surplus > room {
			surplus = room
		}
		if surplus > len(act) {
			surplus = len(act)
		}
		if surplus > 0 {
			demote := make([]int, surplus)
			for i := 0; i < surplus; i++ {
				demote[i] = act[i].idx
			}
			e.adaptCooldown = adaptReshapeCooldown
			return RotationAction{DemoteToStandby: demote}
		}
	}

	// (4) Grow only on sustained saturation, without draining standby below adaptStandbyMin.
	if e.adaptSatTicks >= adaptHysteresis && aliveCount < adaptCap {
		// Grow the download target, counting only download-class legs.
		e.adaptTarget = min(aliveCount-forwardExtra-nonDLActive+1, adaptCap)
		e.adaptSatTicks = 0
		e.adaptCooldown = adaptReshapeCooldown
		if healthyPromotable >= 0 && standbyCount > adaptStandbyMin {
			return RotationAction{PromoteFromStandby: []int{healthyPromotable}}
		}
		return RotationAction{AddLeg: true}
	}

	// (4b) Grow forward on sustained upload saturation with a fresh forward-only leg, since a
	// standby is full-duplex.
	if e.adaptFwdSatTicks >= adaptHysteresis && aliveCount < adaptCap && desiredActive < adaptCap {
		e.adaptFwdTarget++
		if e.adaptFwdTarget > adaptCap {
			e.adaptFwdTarget = adaptCap
		}
		e.adaptFwdSatTicks = 0
		e.adaptCooldown = adaptReshapeCooldown
		return RotationAction{AddForwardLeg: true}
	}

	// (5) On sustained idle shrink toward adaptRevActive, never leg 0, counting only
	// download-class legs.
	if e.adaptIdleCount >= adaptHysteresis && aliveCount-forwardExtra-nonDLActive > adaptRevActive && newestAliveIdx > 0 {
		e.adaptIdleCount = 0
		e.adaptTarget = max(aliveCount-forwardExtra-nonDLActive-1, adaptRevActive)
		e.adaptCooldown = adaptReshapeCooldown
		if standbyCount < adaptStandbyMax {
			return RotationAction{DemoteToStandby: []int{newestAliveIdx}}
		}
		return RotationAction{DropLegs: []int{newestAliveIdx}}
	}

	// (5b) On sustained upload idle shrink the forward width, never leg 0.
	if e.adaptFwdIdleCount >= adaptHysteresis && e.adaptFwdTarget > adaptFwdActive && aliveCount > adaptFwdActive && newestAliveIdx > 0 {
		e.adaptFwdIdleCount = 0
		e.adaptFwdTarget--
		if e.adaptFwdTarget < adaptFwdActive {
			e.adaptFwdTarget = adaptFwdActive
		}
		e.adaptCooldown = adaptReshapeCooldown
		if standbyCount < adaptStandbyMax {
			return RotationAction{DemoteToStandby: []int{newestAliveIdx}}
		}
		return RotationAction{DropLegs: []int{newestAliveIdx}}
	}

	return RotationAction{}
}

// legUnhealthyLat reports a gross latency outlier. Unknown latency (<= 0) is healthy.
func legUnhealthyLat(lat, median float64) bool {
	if lat <= 0 {
		return false
	}
	if lat > adaptLatCeilingMs {
		return true
	}
	if median > 0 && lat > adaptOutlierMult*median {
		return true
	}
	return false
}

// legLowThroughput reports a recv rate below adaptThroughputOutlierFrac of the median. An
// unknown rate or median is not an outlier.
func legLowThroughput(rate, medianRate float64) bool {
	if medianRate <= 0 {
		return false
	}
	return rate < adaptThroughputOutlierFrac*medianRate
}

// --- ledbat (delay-based scavenger) ---

const (
	// ledbatAlpha is the EWMA factor for per-leg delay, matching the other controllers.
	ledbatAlpha = 0.3
	// ledbatTargetMs is the queuing delay above a leg's base that means congestion. RFC 6817
	// uses 100ms, and 60ms yields sooner.
	ledbatTargetMs = 60.0
	// ledbatMinActive is the yield floor the active set never shrinks below.
	ledbatMinActive = 1
)

// tickLedbat parks the most queued leg (never leg 0) when delay exceeds target, else
// promotes a standby up to ledbatMux. No time or rand.
func (e *Engine) tickLedbat(legs []LegInfo) RotationAction {
	for k := range e.ledbatSeen {
		delete(e.ledbatSeen, k)
	}
	for _, l := range legs {
		tid := l.TransportID
		if tid == "" {
			continue
		}
		e.ledbatSeen[tid] = true
		if !l.Alive || l.LatencyMs <= 0 {
			continue
		}
		sample := float64(l.LatencyMs)
		if prev, ok := e.ledbatEWMA[tid]; ok {
			e.ledbatEWMA[tid] = ledbatAlpha*sample + (1-ledbatAlpha)*prev
		} else {
			e.ledbatEWMA[tid] = sample
		}
		sm := e.ledbatEWMA[tid]
		if b, ok := e.ledbatBase[tid]; !ok || sm < b {
			e.ledbatBase[tid] = sm
		}
	}
	for tid := range e.ledbatEWMA {
		if !e.ledbatSeen[tid] {
			delete(e.ledbatEWMA, tid)
		}
	}
	for tid := range e.ledbatBase {
		if !e.ledbatSeen[tid] {
			delete(e.ledbatBase, tid)
		}
	}

	sets := classifyLegs(legs)
	// No active legs — bring one up from the parked reserve (no fresh dial).
	if sets.activeCount == 0 {
		if sets.promotable >= 0 {
			return RotationAction{PromoteFromStandby: []int{sets.promotable}}
		}
		return RotationAction{}
	}

	// maxQ includes leg 0, but worstIdx excludes it so the primary is never parked.
	maxQ := 0.0
	worstIdx := -1
	worstQ := 0.0
	for _, l := range legs {
		if !l.Alive || l.Standby {
			continue
		}
		sm, ok := e.ledbatEWMA[l.TransportID]
		if !ok {
			continue
		}
		q := sm - e.ledbatBase[l.TransportID]
		if q > maxQ {
			maxQ = q
		}
		if l.Index == 0 {
			continue
		}
		if worstIdx == -1 || q > worstQ {
			worstIdx, worstQ = l.Index, q
		}
	}

	// BACK OFF: congestion detected — park the worst active (non-primary) leg,
	// yielding capacity, until we reach the floor.
	if maxQ > ledbatTargetMs && sets.activeCount > ledbatMinActive && worstIdx >= 0 {
		return RotationAction{DemoteToStandby: []int{worstIdx}}
	}

	// GROW: no self-induced queuing and below the cap — re-promote one parked leg.
	if maxQ <= ledbatTargetMs && sets.activeCount < ledbatMux && sets.promotable >= 0 {
		return RotationAction{PromoteFromStandby: []int{sets.promotable}}
	}
	return RotationAction{}
}

// --- coupled (MPTCP-style coupled congestion control) ---

const (
	// coupledMux is the modest symmetric mux the coupled preset provisions and
	// the CEILING the cautious coupled-increase grows the active set back up to.
	coupledMux = 4
	// coupledFloor is the minimum active width the coupled-decrease will never
	// shed below — the aggregate keeps at least this many legs carrying traffic.
	coupledFloor = 2
	// coupledAlpha smooths per-leg latency (the worst-leg tiebreak signal).
	coupledAlpha = 0.3
	// coupledCooldownTicks holds the active set steady for a few ticks after any
	// grow/shed so a transient loss blip can't churn the mux every tick.
	coupledCooldownTicks = 3
)

// tickCoupled makes one change per tick, shedding the worst leg when loss rises and growing
// by one only when all are loss-free. Deterministic.
func (e *Engine) tickCoupled(legs []LegInfo) RotationAction {
	for k := range e.coupledSeen {
		delete(e.coupledSeen, k)
	}
	activeCount := 0
	standbyCount := 0
	promotable := -1
	worstIdx := -1
	worstScore := -1.0
	anyRisingLoss := false
	for _, l := range legs {
		tid := l.TransportID
		if tid != "" {
			e.coupledSeen[tid] = true
		}
		if !l.Alive {
			continue
		}
		if l.Standby {
			standbyCount++
			if promotable == -1 || l.Index < promotable {
				promotable = l.Index
			}
			continue
		}
		activeCount++
		if tid == "" {
			continue
		}
		if l.LatencyMs > 0 {
			sample := float64(l.LatencyMs)
			if prev, ok := e.coupledLatEWMA[tid]; ok {
				e.coupledLatEWMA[tid] = coupledAlpha*sample + (1-coupledAlpha)*prev
			} else {
				e.coupledLatEWMA[tid] = sample
			}
		}
		var retransDelta, sentDelta uint64
		if prev, ok := e.coupledPrevRetransmits[tid]; ok && l.Retransmits >= prev {
			retransDelta = l.Retransmits - prev
		}
		if prev, ok := e.coupledPrevSent[tid]; ok && l.SentBytes >= prev {
			sentDelta = l.SentBytes - prev
		}
		e.coupledPrevRetransmits[tid] = l.Retransmits
		e.coupledPrevSent[tid] = l.SentBytes
		if retransDelta > 0 {
			anyRisingLoss = true
		}
		// Loss is retransmits per ~1KB segment sent, latency breaks ties and leg 0 is never shed.
		sentSegs := sentDelta / 1024
		lossRatio := float64(retransDelta) / float64(sentSegs+1)
		score := lossRatio*1e6 + e.coupledLatEWMA[tid]
		if l.Index != 0 && score > worstScore {
			worstScore = score
			worstIdx = l.Index
		}
	}
	for tid := range e.coupledLatEWMA {
		if !e.coupledSeen[tid] {
			delete(e.coupledLatEWMA, tid)
		}
	}
	for tid := range e.coupledPrevRetransmits {
		if !e.coupledSeen[tid] {
			delete(e.coupledPrevRetransmits, tid)
		}
	}
	for tid := range e.coupledPrevSent {
		if !e.coupledSeen[tid] {
			delete(e.coupledPrevSent, tid)
		}
	}

	if e.coupledCooldown > 0 {
		e.coupledCooldown--
	}

	// (0) No active legs — bring capacity up (recovery, bypasses cooldown).
	if activeCount == 0 {
		if promotable >= 0 {
			return RotationAction{PromoteFromStandby: []int{promotable}}
		}
		return RotationAction{AddLeg: true}
	}
	// (1) Restore the floor if an active leg dropped (recovery, bypasses cooldown).
	if activeCount < coupledFloor {
		if promotable >= 0 {
			return RotationAction{PromoteFromStandby: []int{promotable}}
		}
		return RotationAction{AddLeg: true}
	}
	// Anti-churn: hold the set steady during cooldown.
	if e.coupledCooldown > 0 {
		return RotationAction{}
	}

	// (2) Coupled DECREASE: congestion (rising loss on any active leg) -> shed the
	// worst leg so aggregate aggressiveness stays bounded.
	if anyRisingLoss && activeCount > coupledFloor && worstIdx > 0 {
		e.coupledCooldown = coupledCooldownTicks
		if standbyCount < nodipStandbyMax {
			return RotationAction{DemoteToStandby: []int{worstIdx}}
		}
		return RotationAction{DropLegs: []int{worstIdx}}
	}
	// (3) Coupled INCREASE (LIA-cautious): the whole active set is loss-free and we
	// are below the ceiling -> promote at most one warm spare.
	if !anyRisingLoss && activeCount < coupledMux && promotable >= 0 {
		e.coupledCooldown = coupledCooldownTicks
		return RotationAction{PromoteFromStandby: []int{promotable}}
	}
	return RotationAction{}
}
