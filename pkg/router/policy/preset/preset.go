// Package preset pkg/router/policy/preset/preset.go c2-net-routing
//
// The one source of the built-in presets' logic, in pure Go so TinyGo can use it. The wasm
// bundle wraps it, and parity_test.go checks they agree.
package preset

import "strings"

// Candidate mirrors policy.Candidate / CandidateWire: a concrete
// route option the policy may pick or shape.
type Candidate struct {
	Hops           []string
	HopsGeo        []string
	EstLatencyMs   int
	TransportKinds []string
}

// Context mirrors policy.RoutingContext. NowUnixNano is an integer so wasm and native share
// one clock.
type Context struct {
	App               string
	PeerPK            string
	Port              uint16
	NowUnixNano       int64
	CLIOverrides      map[string]string
	DirectDial        bool
	TransportKind     string
	ReverseCandidates []Candidate
}

// LegInfo mirrors policy.LegInfo / LegInfoWire: a per-leg
// telemetry snapshot the tick engine reasons over.
type LegInfo struct {
	Index       int
	Kind        string
	TransportID string
	LatencyMs   int
	Alive       bool
	Standby     bool
	// Direct is the one-hop forward-only leg of a unidirectional group, kept out of the
	// reverse-active budget.
	Direct bool
	// Flipped is the group's flip state. A leg carries download when Direct == Flipped. Always
	// false for a symmetric group.
	Flipped     bool
	SentBytes   uint64
	RecvBytes   uint64
	Retransmits uint64
	Hops        []string
}

// Spec mirrors policy.RouteSpec. A zero Spec means the visor default.
type Spec struct {
	Chosen                  *Candidate
	ReverseChosen           *Candidate
	Mux                     int
	ForwardMux              int
	ReverseMux              int
	MinHops                 int
	ForwardMinHops          int
	ReverseMinHops          int
	Fallback                string
	Distribution            string
	RotationIntervalSeconds int
}

// RotationAction mirrors policy.RotationAction, at most one change per tick. Zero is no-op.
type RotationAction struct {
	DropLegs           []int
	AddLeg             bool
	ExcludeHops        []string
	DemoteToStandby    []int
	PromoteFromStandby []int
	// AddForwardLeg requests one more forward-only leg, on sustained upload saturation.
	AddForwardLeg bool
}

// Decide dispatches to the named preset. Unknown or empty falls back to app-mux, as in the
// wasm bundle.
func Decide(name string, ctx Context, cands []Candidate) Spec {
	switch name {
	case "rotating-bw":
		return decideRotatingBW(ctx)
	case "latency-adaptive":
		return decideLatencyAdaptive(ctx)
	case "elastic-mux":
		return decideElasticMux(ctx)
	case "probe-and-prune":
		return decideProbeAndPrune(ctx)
	case "coupled":
		return decideCoupled(ctx)
	case "adaptive":
		return decideAdaptive(ctx, cands)
	case "app-mux":
		return decideAppMux(ctx)
	case "geo-avoid":
		return decideGeoAvoid(ctx, cands)
	case "transport-diverse":
		return decideTransportDiverse(ctx, cands)
	case "trust-tiered":
		return decideTrustTiered(ctx, cands)
	case "time-of-day":
		return decideTimeOfDay(ctx)
	case "ledbat":
		return decideLedbat(ctx)
	default:
		return decideAppMux(ctx)
	}
}

// decideAppMux is static mux and min_hops per app, single route for latency-sensitive apps.
func decideAppMux(ctx Context) Spec {
	switch ctx.App {
	case "vpn-client":
		return Spec{Mux: 4, MinHops: 2}
	case "skychat":
		// Chat is latency-sensitive — single route, lowest mux.
		return Spec{Mux: 1}
	default:
		// Everything else: visor defaults (empty spec).
		return Spec{}
	}
}

// targetMux is rotating-bw's mux size. Keep it equal to the Mux from decideRotatingBW.
const targetMux = 4

// decideRotatingBW is the privacy preset, targetMux multi-hop legs with equal spread and one
// warm spare to rotate in every 90s.
func decideRotatingBW(ctx Context) Spec {
	// Do not gate on built-in app names, since a named session dials under its own name. Only
	// skip latency-sensitive apps.
	switch ctx.App {
	case "skychat", "skychat-client":
		return Spec{Mux: 1}
	}
	// min_hops>=2 also avoids the direct fast path, which would drop the mux.
	return Spec{
		// targetMux active + 1 warm standby (see tickRotatingBW).
		Mux:                     targetMux + 1,
		MinHops:                 2,
		RotationIntervalSeconds: 90,
		// Round-robin spreads bytes equally for privacy. "auto" would pin them to the fastest leg.
		Distribution: "round-robin",
	}
}

// decideLatencyAdaptive is a 4-wide mux with one spare, re-evaluated every 30s to evict the
// slowest leg. Other apps get defaults.
func decideLatencyAdaptive(ctx Context) Spec {
	switch ctx.App {
	case "vpn-client", "skysocks-client", "skynet-client":
		return Spec{
			Mux:                     5,
			MinHops:                 2,
			RotationIntervalSeconds: 30,
			Distribution:            "auto",
		}
	}
	return Spec{}
}

// decideElasticMux starts with 2 legs and lets the on_tick AIMD controller resize.
func decideElasticMux(ctx Context) Spec {
	switch ctx.App {
	case "vpn-client", "skysocks-client", "skynet-client":
		return Spec{
			Mux:                     2,
			MinHops:                 2,
			RotationIntervalSeconds: 20,
			Distribution:            "auto",
		}
	}
	return Spec{}
}

// decideProbeAndPrune holds a 3-way multi-hop mux that on_tick refines.
func decideProbeAndPrune(ctx Context) Spec {
	switch ctx.App {
	case "vpn-client", "skysocks-client", "skynet-client":
		return Spec{
			Mux:                     3,
			MinHops:                 2,
			RotationIntervalSeconds: 30,
			Distribution:            "auto",
		}
	}
	return Spec{}
}

// decideCoupled is experimental, after MPTCP LIA/OLIA. A modest mux that grows one leg per
// tick without loss and sheds the worst on congestion.
func decideCoupled(ctx Context) Spec {
	switch ctx.App {
	case "skychat", "skychat-client":
		return Spec{Mux: 1}
	case "vpn-client", "skysocks-client", "skynet-client":
		return Spec{
			Mux:                     coupledMux,
			MinHops:                 2,
			RotationIntervalSeconds: 20,
			// Weight bytes toward the best legs, not round-robin onto a congested one.
			Distribution: "auto",
		}
	}
	return Spec{}
}

// decideAdaptive is the opt-in preset for every app but chat. Legs are set up full-duplex so
// they enter tps[], and asymmetry is applied at send time.
func decideAdaptive(ctx Context, cands []Candidate) Spec {
	// Apply adaptive width overrides from cli_overrides before sizing.
	ApplyOverrideTunables(ctx.CLIOverrides)
	switch ctx.App {
	case "skychat", "skychat-client":
		// Latency-sensitive chat: single lean route, lowest mux.
		return Spec{Mux: 1}
	}
	spec := Spec{
		// Symmetric Mux makes every leg full-duplex.
		Mux:                     AdaptRevActive() + AdaptStandbyMax(),
		RotationIntervalSeconds: 20,
		// Weight by measured throughput with a cold-leg floor, so a slow leg cannot stall reorder.
		Distribution: "capacity",
	}
	if anyKnownTransportKind(cands) {
		spec.Chosen = mostTransportDiverse(cands)
	}
	return spec
}

// anyKnownTransportKind reports whether real kind metadata exists. Without it skip diversity
// refinement.
func anyKnownTransportKind(cands []Candidate) bool {
	for i := range cands {
		for _, k := range cands[i].TransportKinds {
			if strings.TrimSpace(k) != "" {
				return true
			}
		}
	}
	return false
}

// mostTransportDiverse returns the candidate with the most distinct transport kinds, ties to
// lower latency, or nil if none.
func mostTransportDiverse(cands []Candidate) *Candidate {
	var best *Candidate
	bestDiversity := -1
	for i := range cands {
		d := distinctCount(cands[i].TransportKinds)
		switch {
		case d > bestDiversity:
			c := cands[i]
			best, bestDiversity = &c, d
		case d == bestDiversity && best != nil && cands[i].EstLatencyMs < best.EstLatencyMs:
			c := cands[i]
			best = &c
		}
	}
	return best
}

// ledbatMux is the ledbat preset's mux size and hard cap, lean because it is a scavenger.
const ledbatMux = 3

// decideLedbat is experimental, after LEDBAT (RFC 6817). A small mux that tickLedbat shrinks
// when queuing delay rises.
func decideLedbat(ctx Context) Spec {
	switch ctx.App {
	case "skychat", "skychat-client":
		return Spec{Mux: 1}
	}
	return Spec{
		Mux:                     ledbatMux,
		MinHops:                 2,
		RotationIntervalSeconds: 20,
		Distribution:            "auto",
	}
}

// --- conditional presets: constrain WHICH path is chosen, by route metadata ---

// splitSet parses a comma/space-separated override value into a lowercased
// membership set. Empty input yields an empty (never-nil) set.
func splitSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if f != "" {
			out[strings.ToLower(f)] = true
		}
	}
	return out
}

// decideGeoAvoid picks the fastest candidate avoiding cli_overrides["avoid_geo"] countries.
// If none is clean it defers to the router.
func decideGeoAvoid(ctx Context, cands []Candidate) Spec {
	blocked := splitSet(ctx.CLIOverrides["avoid_geo"])
	if len(blocked) == 0 || len(cands) == 0 {
		return Spec{} // nothing to enforce
	}
	var best *Candidate
	for i := range cands {
		if candidateTransitsBlockedGeo(cands[i], blocked) {
			continue
		}
		if best == nil || cands[i].EstLatencyMs < best.EstLatencyMs {
			c := cands[i]
			best = &c
		}
	}
	if best == nil {
		return Spec{} // every candidate violates; let the router decide
	}
	return Spec{Chosen: best, MinHops: 2}
}

// candidateTransitsBlockedGeo reports whether any of the candidate's per-hop
// countries is in the blocked set.
func candidateTransitsBlockedGeo(c Candidate, blocked map[string]bool) bool {
	for _, g := range c.HopsGeo {
		if blocked[strings.ToLower(g)] {
			return true
		}
	}
	return false
}

// decideTransportDiverse picks the candidate with the most distinct transport types.
func decideTransportDiverse(_ Context, cands []Candidate) Spec {
	best := mostTransportDiverse(cands)
	if best == nil {
		return Spec{}
	}
	// A mux of 2 over the diverse path keeps a spare leg on a different carrier.
	return Spec{Chosen: best, Mux: 2, MinHops: 2}
}

// distinctCount counts unique (case-folded) entries in a slice.
func distinctCount(xs []string) int {
	seen := map[string]bool{}
	for _, x := range xs {
		seen[strings.ToLower(x)] = true
	}
	return len(seen)
}

// decideTrustTiered takes the fastest fully trusted candidate (cli_overrides["trusted_pks"]),
// else the one with most trusted hops.
func decideTrustTiered(ctx Context, cands []Candidate) Spec {
	trusted := splitSet(ctx.CLIOverrides["trusted_pks"])
	if len(trusted) == 0 || len(cands) == 0 {
		return Spec{}
	}
	var bestFull, bestPartial *Candidate
	bestPartialScore := -1
	for i := range cands {
		n := trustedHopCount(cands[i], trusted)
		if len(cands[i].Hops) > 0 && n == len(cands[i].Hops) {
			if bestFull == nil || cands[i].EstLatencyMs < bestFull.EstLatencyMs {
				c := cands[i]
				bestFull = &c
			}
		}
		if n > bestPartialScore {
			c := cands[i]
			bestPartial, bestPartialScore = &c, n
		}
	}
	if bestFull != nil {
		return Spec{Chosen: bestFull, MinHops: 2}
	}
	if bestPartial != nil {
		return Spec{Chosen: bestPartial, MinHops: 2}
	}
	return Spec{}
}

// trustedHopCount counts how many of a candidate's hops are in the trusted set.
func trustedHopCount(c Candidate, trusted map[string]bool) int {
	n := 0
	for _, h := range c.Hops {
		if trusted[strings.ToLower(h)] {
			n++
		}
	}
	return n
}

// decideTimeOfDay gives a single route in cli_overrides["business_hours"] (UTC, default
// "9-17") and a wide rotating mux outside it.
func decideTimeOfDay(ctx Context) Spec {
	startH, endH := parseHourRange(ctx.CLIOverrides["business_hours"], 9, 17)
	if inHourRange(hourOfDayUTC(ctx.NowUnixNano), startH, endH) {
		return Spec{Mux: 1} // business hours: lean + low-latency
	}
	// off-hours: privacy-wide mux (mirrors rotating-bw's shape)
	return Spec{Mux: 4, MinHops: 2, Distribution: "round-robin", RotationIntervalSeconds: 90}
}

// hourOfDayUTC returns the UTC hour (0-23) of a unix-nanosecond timestamp using
// only integer arithmetic (avoids a "time" import in the wasm guest).
func hourOfDayUTC(unixNano int64) int {
	if unixNano <= 0 {
		return 0
	}
	secOfDay := (unixNano / 1e9) % 86400
	return int(secOfDay / 3600)
}

// parseHourRange parses "START-END" (24h) from an override, falling back to the
// given defaults on empty/malformed input.
func parseHourRange(s string, defStart, defEnd int) (int, int) {
	a, b, ok := strings.Cut(strings.TrimSpace(s), "-")
	if !ok {
		return defStart, defEnd
	}
	start, okA := atoiHour(a)
	end, okB := atoiHour(b)
	if !okA || !okB {
		return defStart, defEnd
	}
	return start, end
}

// atoiHour parses a 0-23 hour string; returns ok=false otherwise.
func atoiHour(s string) (int, bool) {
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
	if n < 0 || n > 23 {
		return 0, false
	}
	return n, true
}

// inHourRange reports whether hour is within [start, end), handling a window
// that wraps past midnight (start > end, e.g. 22-6).
func inHourRange(hour, start, end int) bool {
	if start <= end {
		return hour >= start && hour < end
	}
	return hour >= start || hour < end // wraps midnight
}

// medianSorted returns the median of an already-sorted float slice (mean of
// the two middle elements for an even count).
func medianSorted(s []float64) float64 {
	n := len(s)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// reliableMuxKind reports whether a transport type can anchor a mux, true for stcpr, sudph,
// squicr and stcp.
func reliableMuxKind(kind string) bool {
	switch kind {
	case "stcpr", "sudph", "squicr", "stcp":
		return true
	}
	return false
}
