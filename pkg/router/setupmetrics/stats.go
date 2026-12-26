// Package setupmetrics pkg/router/setupmetrics/stats.go c2-net-routing
//
// requests. It complements victoria_metrics.go with a snapshot for RPC and CLI, sorting
// failures into a few reasons. The collector is safe for concurrent use.
package setupmetrics

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
)

// FailureReason is a short stable identifier for why a route setup failed. Keep values
// lowercase snake so they render cleanly in JSON and CLI tables.
type FailureReason string

// Failure reason categories, kept few on purpose. Unclassified failures are ReasonUnknown and
// keep the raw error in the RecentFailures ring.
const (
	ReasonInvalidRoute            FailureReason = "invalid_route"            // BidirectionalRoute.Check failed
	ReasonRuleGeneration          FailureReason = "rule_generation"          // GenerateRules returned ErrNoKey etc.
	ReasonIDReservation           FailureReason = "id_reservation"           // ReserveRouteIDs failed dialing the destination
	ReasonSourceUnreachable       FailureReason = "source_unreachable"       // ReserveRouteIDs could not reach the SOURCE visor (not the dst's fault)
	ReasonIntermediateUnreachable FailureReason = "intermediate_unreachable" // ReserveRouteIDs could not reach an INTERMEDIATE visor (not the dst's fault)
	ReasonIntermediaryRules       FailureReason = "intermediary_rules"       // BroadcastIntermediaryRules failed
	ReasonDestinationRules        FailureReason = "destination_rules"        // AddEdgeRules on destination router failed
	ReasonContextDeadline         FailureReason = "context_deadline"         // overall request timed out
	ReasonContextCanceled         FailureReason = "context_canceled"         // caller canceled before completion
	ReasonConcurrencyLimit        FailureReason = "concurrency_limit"        // dropped at the accept loop backpressure check
	ReasonCircuitOpen             FailureReason = "circuit_open"             // per-destination breaker short-circuited the setup
	ReasonUnknown                 FailureReason = "unknown"                  // failure classifier could not decide
)

// FailureEvent captures a single failed setup attempt with enough
// context to start an investigation without a log trawl.
type FailureEvent struct {
	Timestamp  time.Time     `json:"timestamp"`
	SrcPK      string        `json:"src_pk"`
	DstPK      string        `json:"dst_pk"`
	HopCount   int           `json:"hop_count"`
	Reason     FailureReason `json:"reason"`
	Error      string        `json:"error"`
	DurationMs int64         `json:"duration_ms"`
}

// LatencyStats are percentile summaries (milliseconds) computed over the
// collector's latency ring on demand.
type LatencyStats struct {
	Count uint64 `json:"count"`
	Min   int64  `json:"min_ms"`
	Max   int64  `json:"max_ms"`
	Mean  int64  `json:"mean_ms"`
	P50   int64  `json:"p50_ms"`
	P95   int64  `json:"p95_ms"`
	P99   int64  `json:"p99_ms"`
}

// DestStat is a per-destination counter that surfaces busy and failing visors. Its circuit
// state is as of the last update.
type DestStat struct {
	PK      string `json:"pk"`
	Total   uint64 `json:"total"`
	Failed  uint64 `json:"failed"`
	Circuit string `json:"circuit,omitempty"`
}

// CircuitState is the per-destination breaker state. "closed" is normal, "open" fails new
// setups fast, and "half_open" allows one probe.
type CircuitState string

const (
	// CircuitClosed means setups to this destination proceed normally.
	CircuitClosed CircuitState = "closed"
	// CircuitOpen means setups to this destination are short-circuited.
	CircuitOpen CircuitState = "open"
	// CircuitHalfOpen means one probe setup is allowed to test recovery.
	CircuitHalfOpen CircuitState = "half_open"
)

// BreakerState is the JSON view of a breaker that is not closed. Snapshot omits closed ones,
// so a stuck half-open probe is visible to an operator.
type BreakerState struct {
	State            CircuitState `json:"state"`
	OpenedAt         time.Time    `json:"opened_at"`
	ConsecutiveFails int          `json:"consecutive_fails"`
	ProbeInFlight    bool         `json:"probe_in_flight"`
}

// Circuit breaker defaults for the setup.circuit_* router settings. Live values are read
// through the accessors below, so they can change without a restart.
const (
	// CircuitBreakerEnabledDefault is off, because one setup node cannot see what the source
	// already has and a wrongly blamed failure locks every caller out of that destination.
	CircuitBreakerEnabledDefault = false
	// CircuitFailureThresholdDefault is the consecutive failures that open the breaker. It is 3
	// because a stale intermediate dmsg session (error 202) fails repeatedly.
	CircuitFailureThresholdDefault = 3
	// CircuitOpenDurationDefault is how long the breaker stays open before a probe. It matches
	// dmsg's ~5 minute session refresh, so earlier retries would hit the same stale state.
	CircuitOpenDurationDefault = 5 * time.Minute
	// CircuitMaxOpenDurationDefault force-closes a breaker after this long, so stale RSN dmsg
	// sessions cannot lock out a live destination. It allows about 6 probes.
	CircuitMaxOpenDurationDefault = 30 * time.Minute
	// CircuitFailureWindowDefault is the window consecutive failures must fall within. Older
	// failures reset the counter.
	CircuitFailureWindowDefault = 5 * time.Minute
)

// circuitEnabled reports whether breakers may open. When off, failures are still counted but
// no caller is refused and no probe slot is taken.
func circuitEnabled() bool { return routersettings.SetupCircuitBreaker.Bool() }

// circuitFailureThreshold is the live setup.circuit_fail_threshold.
func circuitFailureThreshold() int { return routersettings.SetupCircuitFailThreshold.Int() }

// circuitOpenDuration is the live setup.circuit_open_duration.
func circuitOpenDuration() time.Duration { return routersettings.SetupCircuitOpenDuration.Duration() }

// circuitMaxOpenDuration is the live setup.circuit_max_open_duration.
func circuitMaxOpenDuration() time.Duration {
	return routersettings.SetupCircuitMaxOpenDuration.Duration()
}

// circuitFailureWindow is the live setup.circuit_fail_window.
func circuitFailureWindow() time.Duration { return routersettings.SetupCircuitFailWindow.Duration() }

// circuitBreaker tracks per-destination consecutive failures apart from DestStat, so
// Reset() does not disturb the breaker's view.
type circuitBreaker struct {
	consecutiveFails int
	firstFailAt      time.Time
	state            CircuitState
	openedAt         time.Time // last open/re-open time (reset on each half_open→open transition)
	firstOpenedAt    time.Time // first time the breaker tripped; used for circuitMaxOpenDuration
	probeInFlight    bool      // a single half-open probe is in flight; gate concurrent probes
}

// StatsSnapshot is the JSON view exposed over RPC and CLI. It is a point-in-time copy made
// under the collector's mutex, so it is safe to marshal.
type StatsSnapshot struct {
	// Version is the build of the setup node that answered.
	Version   string    `json:"version,omitempty"`
	StartedAt time.Time `json:"started_at"`
	UptimeSec int64     `json:"uptime_sec"`

	TotalRequests    uint64 `json:"total_requests"`
	Successful       uint64 `json:"successful"`
	Failed           uint64 `json:"failed"`
	ConcurrencyDrops uint64 `json:"concurrency_drops"`
	ActiveRequests   int    `json:"active_requests"`

	SuccessRatePct float64 `json:"success_rate_pct"`

	FailuresByReason map[FailureReason]uint64 `json:"failures_by_reason"`

	LatencyMs LatencyStats `json:"latency_ms"`

	// RouteLengthHist maps hop count → number of successful setups.
	RouteLengthHist map[int]uint64 `json:"route_length_hist"`

	// RequestsByKind and RoutesByKind split counts by setup path (see kinds.go). They name no
	// visor, so both are public.
	RequestsByKind map[SetupKind]uint64 `json:"requests_by_kind"`
	RoutesByKind   map[SetupKind]uint64 `json:"routes_by_kind"`

	// Batch is the batched-path summary: sizes seen and per-hop RPCs the
	// coalescing saved. Also aggregate, also public.
	Batch BatchStats `json:"batch"`

	// Top destinations sorted by total request count (descending).
	// Capped at the collector's top-N config.
	TopDestinations []DestStat `json:"top_destinations"`

	// Destinations ranked by failure count (descending). Same cap.
	TopFailedDestinations []DestStat `json:"top_failed_destinations"`

	// Most recent N failures, newest first.
	RecentFailures []FailureEvent `json:"recent_failures"`

	// Breakers holds every non-closed breaker keyed by PK, destinations and intermediates alike.
	// It is omitted when all are closed.
	Breakers map[string]BreakerState `json:"breakers,omitempty"`

	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt *time.Time `json:"last_failure_at,omitempty"`
}

// Collector is a thread-safe aggregator of route-setup attempts. It implements Metrics and
// does not replace the Prometheus output.
type Collector struct {
	mu sync.Mutex

	startedAt time.Time

	total, success, failed uint64
	concurrencyDrops       uint64
	active                 int

	failsByReason map[FailureReason]uint64

	// Successful-setup latency ring, used to compute percentiles on
	// Snapshot. Fixed size to bound memory.
	latencyRing    []int64
	latencyRingIdx int
	latencyRingLen int

	routeLenHist map[int]uint64

	// Per-destination counters, capped at destCapacity. The whole map is reset when it fills,
	// since this is only diagnostic data.
	dests        map[string]*DestStat
	destCapacity int

	// Per-(source, destination) counters for a caller's own rows (own_view.go). Shares
	// destCapacity, and Reset clears it with dests.
	pairs map[string]*DestStat

	// Per-destination breaker state. It shares the dests cap, and Reset() clears both maps
	// together.
	breakers map[string]*circuitBreaker

	// Ring buffer of recent failures. Oldest at index failureRingIdx,
	// newest at (failureRingIdx-1) mod len.
	failureRing    []FailureEvent
	failureRingIdx int
	failureRingLen int

	lastSuccessAt time.Time
	lastFailureAt time.Time

	// Which setup PATH each request took (see kinds.go). Lazily allocated so
	// a collector that never sees a request carries no maps.
	requestsByKind map[SetupKind]uint64
	routesByKind   map[SetupKind]uint64

	// Batched-path counters (see kinds.go).
	batches         uint64
	batchRoutes     uint64
	batchInstalled  uint64
	routesPerBatch  map[int]uint64
	perHopRPCsSaved uint64
}

// CollectorConfig configures the ring buffer / destination cap sizes.
// Zero values mean "use the default".
type CollectorConfig struct {
	LatencyRingSize int // number of recent successful latencies to keep for percentile calc
	FailureRingSize int // number of recent failures to keep in RecentFailures
	DestCapacity    int // max number of distinct destinations to track
}

// Defaults for CollectorConfig.
const (
	defaultLatencyRingSize = 1024
	defaultFailureRingSize = 128
	defaultDestCapacity    = 512
)

// NewCollector returns a ready-to-use Collector.
func NewCollector(cfg CollectorConfig) *Collector {
	if cfg.LatencyRingSize <= 0 {
		cfg.LatencyRingSize = defaultLatencyRingSize
	}
	if cfg.FailureRingSize <= 0 {
		cfg.FailureRingSize = defaultFailureRingSize
	}
	if cfg.DestCapacity <= 0 {
		cfg.DestCapacity = defaultDestCapacity
	}
	return &Collector{
		startedAt:     time.Now(),
		failsByReason: make(map[FailureReason]uint64),
		latencyRing:   make([]int64, cfg.LatencyRingSize),
		routeLenHist:  make(map[int]uint64),
		dests:         make(map[string]*DestStat),
		destCapacity:  cfg.DestCapacity,
		breakers:      make(map[string]*circuitBreaker),
		failureRing:   make([]FailureEvent, cfg.FailureRingSize),
	}
}

// ProbeHolder records the half-open probes one request took so finish() releases them all.
// Use one per request for every Allow* call and RecordRouteContextProbes.
type ProbeHolder struct {
	mu  sync.Mutex
	pks []string
}

// hold records that this request took pk's half-open probe slot.
func (p *ProbeHolder) hold(pk string) {
	if p == nil || pk == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.Contains(p.pks, pk) {
		return
	}
	p.pks = append(p.pks, pk)
}

// take returns the held PKs and empties the holder, so a probe can
// never be resolved twice.
func (p *ProbeHolder) take() []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pks := p.pks
	p.pks = nil
	return pks
}

// AllowDestination reports whether setup to dst may proceed, and starts the half-open probe.
// Call before dialing. Pass the request's ProbeHolder, or nil to inspect without probing.
func (c *Collector) AllowDestination(dstPK cipher.PubKey, held *ProbeHolder) (bool, string) {
	return c.allowPK(dstPK, held)
}

// AllowIntermediate reports whether a path through interPK may proceed, to avoid a ~10s
// id-reservation timeout on a known-bad hop. held matters as in AllowDestination.
func (c *Collector) AllowIntermediate(interPK cipher.PubKey, held *ProbeHolder) (bool, string) {
	return c.allowPK(interPK, held)
}

// allowPK is the shared half-open transition machinery for
// destinations and intermediates.
func (c *Collector) allowPK(pubKey cipher.PubKey, held *ProbeHolder) (bool, string) {
	pk := pubKey.String()
	if pk == "" {
		return true, ""
	}
	// With setup.circuit_breaker off nobody is refused and no probe slot is taken. Failures
	// are still classified and counted below.
	if !circuitEnabled() {
		return true, ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	br, ok := c.breakers[pk]
	if !ok || br.state == CircuitClosed {
		return true, ""
	}
	// Force-reset after circuitMaxOpenDuration, since the destination may be alive while the
	// RSN's dmsg sessions are stale. Fresh traffic opens new paths.
	if !br.firstOpenedAt.IsZero() && time.Since(br.firstOpenedAt) >= circuitMaxOpenDuration() {
		br.state = CircuitClosed
		br.openedAt = time.Time{}
		br.firstOpenedAt = time.Time{}
		br.consecutiveFails = 0
		br.firstFailAt = time.Time{}
		br.probeInFlight = false
		if d, ok := c.dests[pk]; ok {
			d.Circuit = string(CircuitClosed)
		}
		return true, ""
	}
	if br.state == CircuitOpen {
		if time.Since(br.openedAt) < circuitOpenDuration() {
			return false, "circuit open: " + pk + " unreachable"
		}
		// Move to half-open and let this caller probe. An observer (nil holder) passes without
		// taking the probe slot, since nothing would release it.
		if held == nil {
			return true, ""
		}
		br.state = CircuitHalfOpen
		br.probeInFlight = true
		held.hold(pk)
		if d, ok := c.dests[pk]; ok {
			d.Circuit = string(CircuitHalfOpen)
		}
		return true, ""
	}
	// Half-open admits one probe at a time, so waiting callers do not stampede a recovering
	// destination. finish() clears probeInFlight.
	if br.probeInFlight {
		return false, "circuit half-open: probe in flight for " + pk
	}
	if held == nil {
		return true, ""
	}
	br.probeInFlight = true
	held.hold(pk)
	return true, ""
}

// RecordRequest counts active requests. Success and failure are counted only in RecordRoute
// so calling both does not double count.
func (c *Collector) RecordRequest() func(*routing.EdgeRules, *error) {
	c.mu.Lock()
	c.active++
	c.mu.Unlock()
	return func(_ *routing.EdgeRules, _ *error) {
		c.mu.Lock()
		if c.active > 0 {
			c.active--
		}
		c.mu.Unlock()
	}
}

// RecordRoute records under "unknown" labels. Use RecordRouteContext for richer data.
func (c *Collector) RecordRoute() func(*error) {
	return c.RecordRouteContext(context.Background(), cipher.PubKey{}, cipher.PubKey{}, 0)
}

// RecordRouteContext is RecordRoute with context for a FailureEvent. Call it at the top of
// the setup handler and defer the returned closure.
func (c *Collector) RecordRouteContext(ctx context.Context, srcPK, dstPK cipher.PubKey, hopCount int) func(*error) {
	return c.RecordRouteContextProbes(ctx, srcPK, dstPK, hopCount, nil)
}

// RecordRouteContextProbes also releases the probes in held. Callers that consult breakers
// must use it, or a probe blocks recovery until the 30-minute force-reset.
func (c *Collector) RecordRouteContextProbes(ctx context.Context, srcPK, dstPK cipher.PubKey, hopCount int, held *ProbeHolder) func(*error) {
	start := time.Now()
	return func(errp *error) {
		c.finish(ctx, srcPK, dstPK, hopCount, start, errp, held)
	}
}

// RecordConcurrencyDrop is called when a request is refused at the
// accept-loop backpressure check (never reaches the handler).
func (c *Collector) RecordConcurrencyDrop() {
	c.mu.Lock()
	c.concurrencyDrops++
	c.mu.Unlock()
}

func (c *Collector) finish(ctx context.Context, srcPK, dstPK cipher.PubKey, hopCount int, start time.Time, errp *error, held *ProbeHolder) {
	duration := time.Since(start)
	durMs := duration.Milliseconds()

	var err error
	if errp != nil {
		err = *errp
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// Every half-open probe this request took is resolved before we
	// return, whichever branch below runs — see resolveProbesLocked.
	probes := held.take()

	c.total++
	dstStr := dstPK.String()
	destStat := c.touchDest(dstStr)
	// The same counters keyed by (source, destination), so a caller that is not
	// on the survey whitelist can still be served its OWN rows (own_view.go).
	pairStat := c.touchPair(srcPK.String(), dstStr)

	if err == nil {
		c.success++
		c.lastSuccessAt = time.Now()
		if destStat != nil {
			destStat.Total++
		}
		if pairStat != nil {
			pairStat.Total++
		}
		// Success closes and resets the breakers of the destination and every probed
		// intermediate, since the route ran through them.
		c.recordCircuitSuccessLocked(dstStr)
		c.resolveProbesLocked(probes, "", true)
		// Record latency and hop count for successful attempts.
		c.latencyRing[c.latencyRingIdx] = durMs
		c.latencyRingIdx = (c.latencyRingIdx + 1) % len(c.latencyRing)
		if c.latencyRingLen < len(c.latencyRing) {
			c.latencyRingLen++
		}
		if hopCount > 0 {
			c.routeLenHist[hopCount]++
		}
		return
	}

	// Failure path.
	c.failed++
	c.lastFailureAt = time.Now()
	if pairStat != nil {
		pairStat.Total++
	}
	if destStat != nil {
		destStat.Total++
		// destStat.Failed is incremented below only when the failure can be attributed to the
		// destination (see the switch on failedPK).
	}

	// Only id_reservation failures drive breakers. MakeMap dials every hop, so blame the PK that
	// failed to dial, so a bad source or intermediate does not lock out a healthy destination.
	reason := classifyError(ctx, err)
	blameDst := true
	// blamedPK is the breaker this failure was recorded against, if any. Probes on other PKs are
	// released without penalty below.
	var blamedPK string
	if reason == ReasonIDReservation {
		failedPK, ok := failedDialPK(err)
		switch {
		case !ok:
			// The failed PK is unknown (no DialError or a failed RPC call), so blame the destination.
			c.recordCircuitFailureLocked(dstStr)
			blamedPK = dstStr
		case failedPK == dstPK:
			// Destination was the dial target that failed — legit.
			c.recordCircuitFailureLocked(dstStr)
			blamedPK = dstStr
		case failedPK == srcPK:
			// Source visor was unreachable. Do NOT blame the dst.
			reason = ReasonSourceUnreachable
			blameDst = false
		default:
			// An intermediate failed, so blame its own breaker and not the destination, which other
			// parallel routes can still reach through other intermediates.
			reason = ReasonIntermediateUnreachable
			blameDst = false
			c.touchDest(failedPK.String()) // ensure breaker entry exists
			c.recordCircuitFailureLocked(failedPK.String())
			blamedPK = failedPK.String()
		}
	}
	// Release every held probe except the blamed one, since this failure says nothing about
	// them. Otherwise they stay refused until the 30-minute force-reset.
	c.resolveProbesLocked(probes, blamedPK, false)
	if blameDst && destStat != nil {
		destStat.Failed++
	}
	if blameDst && pairStat != nil {
		pairStat.Failed++
	}
	c.failsByReason[reason]++

	// Truncate error strings so a giant rpc payload doesn't blow up
	// the ring buffer.
	errStr := err.Error()
	if len(errStr) > 512 {
		errStr = errStr[:509] + "..."
	}

	event := FailureEvent{
		Timestamp:  time.Now().UTC(),
		SrcPK:      srcPK.String(),
		DstPK:      dstStr,
		HopCount:   hopCount,
		Reason:     reason,
		Error:      errStr,
		DurationMs: durMs,
	}
	c.failureRing[c.failureRingIdx] = event
	c.failureRingIdx = (c.failureRingIdx + 1) % len(c.failureRing)
	if c.failureRingLen < len(c.failureRing) {
		c.failureRingLen++
	}
}

// touchDest returns or creates the DestStat for pk. It returns nil for a new key at
// destCapacity, which means do not track.
func (c *Collector) touchDest(pk string) *DestStat {
	if pk == "" {
		return nil
	}
	if d, ok := c.dests[pk]; ok {
		return d
	}
	if len(c.dests) >= c.destCapacity {
		return nil
	}
	d := &DestStat{PK: pk, Circuit: string(CircuitClosed)}
	c.dests[pk] = d
	c.breakers[pk] = &circuitBreaker{state: CircuitClosed}
	return d
}

// resolveProbesLocked closes held probes on success, else releases all but blamedPK. It must
// cover every exit path so probeInFlight never outlives its request. Needs c.mu.
func (c *Collector) resolveProbesLocked(probes []string, blamedPK string, success bool) {
	for _, pk := range probes {
		if pk == "" || pk == blamedPK {
			continue
		}
		if success {
			c.recordCircuitSuccessLocked(pk)
			continue
		}
		c.releaseProbeLocked(pk)
	}
}

// releaseProbeLocked returns a half-open breaker to open with the probe slot free and
// openedAt and failure count unchanged. Must be called with c.mu held.
func (c *Collector) releaseProbeLocked(pk string) {
	br, ok := c.breakers[pk]
	if !ok || !br.probeInFlight {
		return
	}
	br.probeInFlight = false
	// A concurrent success may already have closed the breaker; don't
	// drag it back open.
	if br.state != CircuitHalfOpen {
		return
	}
	br.state = CircuitOpen
	if d, ok := c.dests[pk]; ok {
		d.Circuit = string(CircuitOpen)
	}
}

// recordCircuitFailureLocked updates the breaker state for pk after a
// failed id_reservation. Must be called with c.mu held.
func (c *Collector) recordCircuitFailureLocked(pk string) {
	if pk == "" {
		return
	}
	// With setup.circuit_breaker off no breaker opens. The caller still classifies and counts
	// the failure.
	if !circuitEnabled() {
		return
	}
	br, ok := c.breakers[pk]
	if !ok {
		// Destination cap was reached and touchDest returned nil;
		// without a DestStat we also have no breaker to update.
		return
	}
	now := time.Now()
	// Reset the consecutive counter if the oldest failure is outside
	// the window — breaker only fires on a burst, not on a slow trickle.
	if br.consecutiveFails > 0 && now.Sub(br.firstFailAt) > circuitFailureWindow() {
		br.consecutiveFails = 0
	}
	if br.consecutiveFails == 0 {
		br.firstFailAt = now
	}
	br.consecutiveFails++

	// A half-open failure re-opens and restarts the cycle timer. firstOpenedAt is kept so
	// circuitMaxOpenDuration can force-close.
	if br.state == CircuitHalfOpen {
		br.state = CircuitOpen
		br.openedAt = now
		br.probeInFlight = false
		if d, ok := c.dests[pk]; ok {
			d.Circuit = string(CircuitOpen)
		}
		return
	}
	// Closed → trip to open once the threshold is reached.
	if br.state == CircuitClosed && br.consecutiveFails >= circuitFailureThreshold() {
		br.state = CircuitOpen
		br.openedAt = now
		br.firstOpenedAt = now
		if d, ok := c.dests[pk]; ok {
			d.Circuit = string(CircuitOpen)
		}
	}
}

// recordCircuitSuccessLocked transitions the breaker to Closed on any
// success. Must be called with c.mu held.
func (c *Collector) recordCircuitSuccessLocked(pk string) {
	if pk == "" {
		return
	}
	br, ok := c.breakers[pk]
	if !ok {
		return
	}
	br.consecutiveFails = 0
	br.firstFailAt = time.Time{}
	br.probeInFlight = false
	if br.state != CircuitClosed {
		br.state = CircuitClosed
		br.openedAt = time.Time{}
		br.firstOpenedAt = time.Time{}
		if d, ok := c.dests[pk]; ok {
			d.Circuit = string(CircuitClosed)
		}
	}
}

// failedDialPK returns the PK that failed to dial from a router.DialError in the chain.
// It matches by interface to avoid an import cycle with router.
func failedDialPK(err error) (cipher.PubKey, bool) {
	type dialFailed interface {
		DialFailedPK() cipher.PubKey
	}
	for err != nil {
		if d, ok := err.(dialFailed); ok {
			return d.DialFailedPK(), true
		}
		err = errors.Unwrap(err)
	}
	return cipher.PubKey{}, false
}

// classifyError maps an error to a FailureReason using errors.Is for sentinels and substring
// matching on the setup node's error strings for the rest.
func classifyError(ctx context.Context, err error) FailureReason {
	if err == nil {
		return ""
	}
	// Check context errors first, since a deadline or cancel is the most useful signal for an
	// operator even when it wraps another error.
	if errors.Is(err, context.DeadlineExceeded) {
		return ReasonContextDeadline
	}
	if errors.Is(err, context.Canceled) {
		return ReasonContextCanceled
	}
	// Sometimes a wrapped ctx err is only visible through the ctx
	// itself. Check as a fallback.
	if ctx != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return ReasonContextDeadline
		}
		if ctx.Err() == context.Canceled {
			return ReasonContextCanceled
		}
	}

	s := strings.ToLower(err.Error())
	switch {
	case strings.Contains(s, "destination circuit breaker open"),
		strings.Contains(s, "circuit open"):
		return ReasonCircuitOpen
	case strings.Contains(s, "broadcast rules to destination"):
		return ReasonDestinationRules
	case strings.Contains(s, "broadcast intermediary rules"),
		strings.Contains(s, "intermediary rules"):
		return ReasonIntermediaryRules
	case strings.Contains(s, "reserve route id"),
		strings.Contains(s, "id reserver"),
		strings.Contains(s, "no client available"):
		return ReasonIDReservation
	case strings.Contains(s, "generate rules"),
		strings.Contains(s, "no key for"):
		return ReasonRuleGeneration
	case strings.Contains(s, "invalid route"),
		strings.Contains(s, "bidirectional route"),
		strings.Contains(s, "null dst"),
		strings.Contains(s, "null src"):
		return ReasonInvalidRoute
	default:
		return ReasonUnknown
	}
}

// Snapshot returns a deep copy of the current state. Safe to marshal.
func (c *Collector) Snapshot() StatsSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Copy counters.
	snap := StatsSnapshot{
		Version:          buildinfo.Version(),
		StartedAt:        c.startedAt,
		UptimeSec:        int64(time.Since(c.startedAt).Seconds()),
		TotalRequests:    c.total,
		Successful:       c.success,
		Failed:           c.failed,
		ConcurrencyDrops: c.concurrencyDrops,
		ActiveRequests:   c.active,
		FailuresByReason: make(map[FailureReason]uint64, len(c.failsByReason)),
		RouteLengthHist:  make(map[int]uint64, len(c.routeLenHist)),
	}
	maps.Copy(snap.FailuresByReason, c.failsByReason)
	maps.Copy(snap.RouteLengthHist, c.routeLenHist)
	if c.total > 0 {
		snap.SuccessRatePct = float64(c.success) / float64(c.total) * 100
	}
	snap.LatencyMs = c.latencyStatsLocked()

	// Which setup path each request took, and what batching bought.
	snap.RequestsByKind, snap.RoutesByKind = c.kindCountsLocked()
	snap.Batch = c.batchStatsLocked()

	// Top destinations (by total) and top failed destinations.
	snap.TopDestinations, snap.TopFailedDestinations = c.topDestsLocked(10)

	// Recent failures, newest first.
	snap.RecentFailures = c.recentFailuresLocked()

	// Non-closed breakers, so an operator can see what route setup is
	// refusing and why without reading the caller's error strings.
	snap.Breakers = c.breakerStatesLocked()

	if !c.lastSuccessAt.IsZero() {
		t := c.lastSuccessAt
		snap.LastSuccessAt = &t
	}
	if !c.lastFailureAt.IsZero() {
		t := c.lastFailureAt
		snap.LastFailureAt = &t
	}

	return snap
}

// Reset clears all counters and ring buffers. Useful before starting a
// diagnostic capture window.
func (c *Collector) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.startedAt = time.Now()
	c.total, c.success, c.failed = 0, 0, 0
	c.concurrencyDrops = 0
	// active deliberately not touched — there may be in-flight requests.
	c.failsByReason = make(map[FailureReason]uint64)
	for i := range c.latencyRing {
		c.latencyRing[i] = 0
	}
	c.latencyRingIdx = 0
	c.latencyRingLen = 0
	c.routeLenHist = make(map[int]uint64)
	c.dests = make(map[string]*DestStat)
	c.pairs = nil
	c.breakers = make(map[string]*circuitBreaker)
	for i := range c.failureRing {
		c.failureRing[i] = FailureEvent{}
	}
	c.failureRingIdx = 0
	c.failureRingLen = 0
	c.lastSuccessAt = time.Time{}
	c.lastFailureAt = time.Time{}
	c.requestsByKind = nil
	c.routesByKind = nil
	c.batches, c.batchRoutes, c.batchInstalled, c.perHopRPCsSaved = 0, 0, 0, 0
	c.routesPerBatch = nil
}

func (c *Collector) latencyStatsLocked() LatencyStats {
	if c.latencyRingLen == 0 {
		return LatencyStats{}
	}
	// Copy active part of ring and sort for percentiles.
	sorted := make([]int64, c.latencyRingLen)
	copy(sorted, c.latencyRing[:c.latencyRingLen])
	slices.Sort(sorted)

	var sum int64
	for _, v := range sorted {
		sum += v
	}
	count := max(c.latencyRingLen, 0)
	return LatencyStats{
		Count: uint64(count), //nolint:gosec // count guarded above
		Min:   sorted[0],
		Max:   sorted[len(sorted)-1],
		Mean:  sum / int64(len(sorted)),
		P50:   percentile(sorted, 0.50),
		P95:   percentile(sorted, 0.95),
		P99:   percentile(sorted, 0.99),
	}
}

func percentile(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := max(int(float64(len(sorted)-1)*p), 0)
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func (c *Collector) topDestsLocked(n int) (byTotal, byFailed []DestStat) {
	all := make([]DestStat, 0, len(c.dests))
	for _, d := range c.dests {
		all = append(all, *d)
	}
	if len(all) == 0 {
		return nil, nil
	}

	// Sort-by-total copy.
	byTotal = make([]DestStat, len(all))
	copy(byTotal, all)
	byTotal = sortDestStats(byTotal, false, n)

	// Sort-by-failed copy, skipping any with zero failures.
	byFailed = make([]DestStat, 0, len(all))
	for _, d := range all {
		if d.Failed > 0 {
			byFailed = append(byFailed, d)
		}
	}
	byFailed = sortDestStats(byFailed, true, n)
	return byTotal, byFailed
}

// sortDestStats sorts by total or failures and truncates to n, breaking ties on the key for
// deterministic output.
func sortDestStats(rows []DestStat, byFailed bool, n int) []DestStat {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i].Total, rows[j].Total
		if byFailed {
			a, b = rows[i].Failed, rows[j].Failed
		}
		if a != b {
			return a > b
		}
		return rows[i].PK < rows[j].PK
	})
	if n > 0 && len(rows) > n {
		rows = rows[:n]
	}
	if len(rows) == 0 {
		return nil
	}
	return rows
}

// breakerStatesLocked copies the non-closed breakers for Snapshot. It returns nil when all
// are closed so the field is left out of the JSON.
func (c *Collector) breakerStatesLocked() map[string]BreakerState {
	var out map[string]BreakerState
	for pk, br := range c.breakers {
		if br.state == CircuitClosed {
			continue
		}
		if out == nil {
			out = make(map[string]BreakerState)
		}
		out[pk] = BreakerState{
			State:            br.state,
			OpenedAt:         br.openedAt.UTC(),
			ConsecutiveFails: br.consecutiveFails,
			ProbeInFlight:    br.probeInFlight,
		}
	}
	return out
}

func (c *Collector) recentFailuresLocked() []FailureEvent {
	if c.failureRingLen == 0 {
		return nil
	}
	out := make([]FailureEvent, 0, c.failureRingLen)
	// Walk newest → oldest.
	for i := 0; i < c.failureRingLen; i++ {
		idx := (c.failureRingIdx - 1 - i + len(c.failureRing)) % len(c.failureRing)
		out = append(out, c.failureRing[idx])
	}
	return out
}
