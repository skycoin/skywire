// Package router pkg/router/settings_dial.go c2-net-routing
//
// Dial-time knobs, in the same catalog as settings.go. Only the preferred-peers list is
// outside it.
package router

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
)

// Compiled dial-time defaults, checked against the catalog by
// TestCatalogDefaultsMatchConstants.
const (
	// The unmeasured-hop cost in pathLatencyScore, above healthy hops so a known 500 ms hop
	// wins.
	dialUnknownLatencyCostDefaultMs = 1000.0

	// The cost of an unmeasured hop on a partly measured path (pathLatencyPartialMs).
	dialUnknownHopPenaltyDefaultMs = 150.0

	// Scales the transport-type and throughput priors. 0 ranks on RTT alone.
	dialPriorScaleDefault = 1.0

	// dialTunnelLegsDefault is 0 — "dial exactly the leg count the app asked
	// for", today's behavior. See DialTunnelLegs.
	dialTunnelLegsDefault = 0
)

// dialPreferPKsV is the preferred-peers list, ranked above carrier and latency. Not a
// catalog knob (not int64).
//
//nolint:gochecknoglobals // package state by design, like the catalog itself
var dialPreferPKsV atomic.Pointer[[]cipher.PubKey]

// ---------------------------------------------------------------------------
// The ranking priors.

// DialUnknownLatencyCostMs is the per-hop cost of a hop with no latency
// measurement, in milliseconds.
func DialUnknownLatencyCostMs() float64 { return routersettings.DialUnknownLatencyCostMs.Ratio() }

// SetDialUnknownLatencyCostMs installs that cost. Negative / NaN / Inf refused;
// 0 drops the penalty.
func SetDialUnknownLatencyCostMs(v float64) bool {
	return setRatio(routersettings.DialUnknownLatencyCostMs, v)
}

// DialUnknownHopPenaltyMs is what one unmeasured hop costs a partially measured
// path, in milliseconds.
func DialUnknownHopPenaltyMs() float64 { return routersettings.DialUnknownHopPenaltyMs.Ratio() }

// SetDialUnknownHopPenaltyMs installs that penalty. Negative / NaN / Inf
// refused; 0 drops the penalty.
func SetDialUnknownHopPenaltyMs(v float64) bool {
	return setRatio(routersettings.DialUnknownHopPenaltyMs, v)
}

// DialTypePriorScale multiplies the transport-TYPE prior (transportTypeCostMs),
// the penalty a hop carries until its link has a throughput measurement.
func DialTypePriorScale() float64 { return routersettings.DialTypePriorScale.Ratio() }

// SetDialTypePriorScale installs that multiplier; 0 removes the term.
func SetDialTypePriorScale(v float64) bool {
	return setRatio(routersettings.DialTypePriorScale, v)
}

// DialThroughputPriorScale multiplies the MEASURED-throughput band penalty in
// transportCostMs.
func DialThroughputPriorScale() float64 { return routersettings.DialThroughputPriorScale.Ratio() }

// SetDialThroughputPriorScale installs that multiplier; 0 removes the term.
func SetDialThroughputPriorScale(v float64) bool {
	return setRatio(routersettings.DialThroughputPriorScale, v)
}

// ---------------------------------------------------------------------------
// Candidate supply.

// DialRouteCandidates is the floor on how many routes a mux dial asks the
// route-finder for (the historical default route count).
func DialRouteCandidates() int { return routersettings.DialCandidates.Int() }

// SetDialRouteCandidates installs that floor. Non-positive is refused.
func SetDialRouteCandidates(n int) bool { return setInt(routersettings.DialCandidates, int64(n)) }

// DialMuxRouteHeadroom is the extra routes requested so disjoint picking can still reach
// the mux degree.
func DialMuxRouteHeadroom() int { return routersettings.DialCandidateHeadroom.Int() }

// SetDialMuxRouteHeadroom installs that headroom. Negative is refused; 0 means
// "ask for exactly the mux degree".
func SetDialMuxRouteHeadroom(n int) bool {
	return setInt(routersettings.DialCandidateHeadroom, int64(n))
}

// The default window must exceed pool depth, or free first hops sit outside the
// rank-ordered answer.
const dialDiversifyCandidatesDefault = 128

// DialDiversifyCandidates is the route count a diversify dial requests, since the top ranks
// are already in use.
func DialDiversifyCandidates() int { return routersettings.DialDiversifyCandidates.Int() }

// SetDialDiversifyCandidates installs that count. Non-positive is refused.
func SetDialDiversifyCandidates(n int) bool {
	return setInt(routersettings.DialDiversifyCandidates, int64(n))
}

// DialForegroundMux bounds how many mux legs are established SYNCHRONOUSLY at
// dial time; the background self-heal fills the rest of the pool.
func DialForegroundMux() int { return routersettings.DialForegroundMux.Int() }

// SetDialForegroundMux installs that bound. Non-positive is refused.
func SetDialForegroundMux(n int) bool { return setInt(routersettings.DialForegroundMux, int64(n)) }

// ---------------------------------------------------------------------------
// Dial-time tunnel width.

// DialTunnelLegs is an app tunnel's leg count (0 as asked, -1 visor mux width, n>1 n). Only
// 1-route dials.
func DialTunnelLegs() int { return routersettings.DialTunnelLegs.Int() }

// dialTunnelLegsFor is DialTunnelLegs with app's overrides.
func dialTunnelLegsFor(app string) int {
	if app == "" {
		return DialTunnelLegs()
	}
	return routersettings.Resolve(app).Int(routersettings.DialTunnelLegs)
}

// SetDialTunnelLegs installs that count. Values below -1 are refused.
func SetDialTunnelLegs(n int) bool { return setInt(routersettings.DialTunnelLegs, int64(n)) }

// muxAppWidthFor returns app's mux.app_width entry. ok is false if missing or not a positive
// count.
func muxAppWidthFor(app string) (int, bool) {
	if app == "" {
		return 0, false
	}
	for _, tok := range routersettings.MuxAppWidth.Strings() {
		name, val, found := strings.Cut(tok, "=")
		if !found || name != app {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || n <= 0 {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// Dead-route evidence and the warm plan cache.

// DeadRouteYoungAge is the "died right after dial" window: a group that lives
// longer than this and then closes is a normal teardown, not a dead route.
func DeadRouteYoungAge() time.Duration { return routersettings.DeadRouteYoungAge.Duration() }

// SetDeadRouteYoungAge installs that window. Non-positive is refused.
func SetDeadRouteYoungAge(d time.Duration) bool {
	return setInt(routersettings.DeadRouteYoungAge, int64(d))
}

// WarmPlanTTL bounds staleness of a cached disjoint plan set in the warm route
// pool.
func WarmPlanTTL() time.Duration { return routersettings.WarmPlanTTL.Duration() }

// PoolBoundRefresh is how often a pooled exit's disjoint routes are re-counted;
// 0 leaves the count to the dials.
func PoolBoundRefresh() time.Duration { return routersettings.PoolBoundRefresh.Duration() }

// SetWarmPlanTTL installs that TTL. Non-positive is refused.
func SetWarmPlanTTL(d time.Duration) bool { return setInt(routersettings.WarmPlanTTL, int64(d)) }

// WarmPlanBucketCap bounds how many distinct disjoint plans the warm pool holds
// per exit.
func WarmPlanBucketCap() int { return routersettings.WarmPlanBucketCap.Int() }

// SetWarmPlanBucketCap installs that cap. Non-positive is refused.
func SetWarmPlanBucketCap(n int) bool {
	return setInt(routersettings.WarmPlanBucketCap, int64(n))
}

// ---------------------------------------------------------------------------
// The prefer-these-peers list.

// DialPreferPKs returns the operator's prefer-these-peers list — the routes
// that should be taken FIRST. Nil when unset (the ranking is untouched).
func DialPreferPKs() []cipher.PubKey {
	p := dialPreferPKsV.Load()
	if p == nil {
		return nil
	}
	return *p
}

// SetDialPreferPKs installs the prefer list. An empty or nil slice clears it.
// A copy is kept so the caller may reuse its slice.
func SetDialPreferPKs(pks []cipher.PubKey) {
	if len(pks) == 0 {
		dialPreferPKsV.Store(nil)
		return
	}
	cp := append([]cipher.PubKey(nil), pks...)
	dialPreferPKsV.Store(&cp)
}

// pathPrefersPK reports whether any hop but the exit reaches a preferred peer. False if the
// list is empty.
func pathPrefersPK(path []routing.Hop) bool {
	want := DialPreferPKs()
	if len(want) == 0 || len(path) == 0 {
		return false
	}
	for i, h := range path {
		if i == len(path)-1 {
			break
		}
		if slices.Contains(want, h.To) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Batched route setup.

// Compiled defaults for the batched-setup knobs. TestCatalogDefaultsMatchConstants
// asserts each against its catalog entry.
const (
	// setupBatchWindowDefault is how long a setup waits for siblings to the same exit. Short,
	// as the first dial pays.
	setupBatchWindowDefault = 40 * time.Millisecond

	// setupBatchMaxDefault is half of routing.MaxBatchRoutes, to stay clear of the protocol
	// limit.
	setupBatchMaxDefault = 16

	// setupFillInflightDefault is concurrent standby-pool dials, which is also the batch a fill
	// can offer.
	setupFillInflightDefault = 8

	// setupPlanClaimTTLDefault covers a slow setup, yet frees a dead dial's claim within a fill
	// round.
	setupPlanClaimTTLDefault = 20 * time.Second
)

// SetupBatchWindow is how long a route setup collects sibling dials to the same
// exit before sending them as one batched request.
func SetupBatchWindow() time.Duration { return routersettings.SetupBatchWindow.Duration() }

// SetSetupBatchWindow installs that window. Non-positive is refused.
func SetSetupBatchWindow(d time.Duration) bool {
	return setInt(routersettings.SetupBatchWindow, int64(d))
}

// SetupBatchMax is the most routes one batched setup request carries. 1 means
// "send singles" — the batch form is never used.
func SetupBatchMax() int { return routersettings.SetupBatchMax.Int() }

// SetSetupBatchMax installs that cap. Non-positive is refused; values above
// routing.MaxBatchRoutes are clamped by the sender.
func SetSetupBatchMax(n int) bool { return setInt(routersettings.SetupBatchMax, int64(n)) }

// SetupFillInflight is how many standby-pool tunnel dials run concurrently.
func SetupFillInflight() int { return routersettings.SetupFillInflight.Int() }

// SetSetupFillInflight installs that bound. Non-positive is refused.
func SetSetupFillInflight(n int) bool { return setInt(routersettings.SetupFillInflight, int64(n)) }

// SetupPlanClaimTTL is how long a concurrent dial holds its claim on an oracle
// candidate path, so N dials in one fill take N distinct intermediates.
func SetupPlanClaimTTL() time.Duration { return routersettings.SetupPlanClaimTTL.Duration() }

// setupFirstHopFilterMaxDefault caps hard first-hop exclusions, only with
// pool.allow_duplicate_route.
const setupFirstHopFilterMaxDefault = 8

// SetupFirstHopFilterMax is the held-hop count past which diversity only ranks, under
// pool.allow_duplicate_route.
func SetupFirstHopFilterMax() int { return routersettings.SetupFirstHopFilterMax.Int() }

// SetupCircuitBreaker reports whether the route setup node's per-destination
// circuit breaker may open. Off by default — see setupmetrics for why.
func SetupCircuitBreaker() bool { return routersettings.SetupCircuitBreaker.Bool() }

// SetSetupCircuitBreaker turns that lockout on or off.
func SetSetupCircuitBreaker(on bool) bool {
	setBool(routersettings.SetupCircuitBreaker, on)
	return true
}

// SetupCircuitFailThreshold is how many consecutive failures attributed to one
// destination trip its breaker.
func SetupCircuitFailThreshold() int { return routersettings.SetupCircuitFailThreshold.Int() }

// SetSetupCircuitFailThreshold installs that threshold. Non-positive is refused.
func SetSetupCircuitFailThreshold(n int) bool {
	return setInt(routersettings.SetupCircuitFailThreshold, int64(n))
}

// SetupCircuitOpenDuration is how long a tripped breaker refuses setups before
// admitting a half-open probe.
func SetupCircuitOpenDuration() time.Duration {
	return routersettings.SetupCircuitOpenDuration.Duration()
}

// SetSetupCircuitOpenDuration installs that duration. Non-positive is refused.
func SetSetupCircuitOpenDuration(d time.Duration) bool {
	return setInt(routersettings.SetupCircuitOpenDuration, int64(d))
}

// SetupCircuitMaxOpenDuration is the total open/half-open time after which a
// breaker is force-closed.
func SetupCircuitMaxOpenDuration() time.Duration {
	return routersettings.SetupCircuitMaxOpenDuration.Duration()
}

// SetSetupCircuitMaxOpenDuration installs that ceiling. Non-positive is refused.
func SetSetupCircuitMaxOpenDuration(d time.Duration) bool {
	return setInt(routersettings.SetupCircuitMaxOpenDuration, int64(d))
}

// SetupCircuitFailWindow is how close together failures must fall to count as
// consecutive.
func SetupCircuitFailWindow() time.Duration {
	return routersettings.SetupCircuitFailWindow.Duration()
}

// SetSetupCircuitFailWindow installs that window. Non-positive is refused.
func SetSetupCircuitFailWindow(d time.Duration) bool {
	return setInt(routersettings.SetupCircuitFailWindow, int64(d))
}
