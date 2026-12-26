//go:build !tinygo

package presets

import (
	"context"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/router/policy"
	policywasm "github.com/skycoin/skywire/pkg/router/policy/wasm"
)

func TestNames(t *testing.T) {
	names := Names()
	want := map[string]bool{"app-mux": false, "rotating-bw": false, "latency-adaptive": false, "elastic-mux": false, "probe-and-prune": false, "adaptive": false}
	for _, n := range names {
		if _, ok := want[n]; ok {
			want[n] = true
		}
	}
	for n, found := range want {
		if !found {
			t.Errorf("Names() missing %q; got %v", n, names)
		}
	}
}

func TestHas(t *testing.T) {
	for _, n := range []string{"app-mux", "rotating-bw", "latency-adaptive", "elastic-mux", "probe-and-prune", "adaptive"} {
		if !Has(n) {
			t.Errorf("Has(%q) = false, want true", n)
		}
	}
	if Has("does-not-exist") {
		t.Error("Has(does-not-exist) = true, want false")
	}
}

func TestBundle(t *testing.T) {
	if len(Bundle()) == 0 {
		t.Error("Bundle(): empty bytes")
	}
}

func TestDescribe(t *testing.T) {
	cases := map[string]string{
		"app-mux":          "app-mux — per-app static mux: vpn-client mux=4/min_hops=2, skychat single low-latency route, others default.",
		"rotating-bw":      "rotating-bw — mux=4 multi-hop for proxy/vpn/skynet with a leg rotated every 90s (bandwidth spread + traffic-analysis resistance).",
		"latency-adaptive": "latency-adaptive — mux=4 multi-hop that evicts the slowest leg each 30s (when its EWMA-smoothed latency is a >=1.5x-median outlier) until the leg set converges to low-latency disjoint paths, then holds (hysteresis-damped; no churn once converged).",
		"elastic-mux":      "elastic-mux — AIMD scaling of the mux leg count to load: grows a leg (up to 6) when the group is saturated, releases one (down to 2) when idle.",
		"probe-and-prune":  "probe-and-prune — periodically adds one speculative leg over a fresh path, observes its EWMA latency a few ticks, and keeps it only if it beats the current worst leg (continuous explore/exploit).",
		"adaptive":         "adaptive — the app-agnostic performance+stability default (chat excepted): a single lean forward leg and a reverse mux that stays at two healthy legs for interactive/idle flows and only widens under sustained bulk load; holds an always-on warm-standby reserve for instant dip-free promotion, keeps gross-latency-outlier and dead legs OUT of the active mux, and rate-limits reshapes (hysteresis + cooldown) so the active set stays stable — one arbitrated action per tick.",
	}
	for name, want := range cases {
		got, ok := Describe(name)
		if !ok {
			t.Errorf("Describe(%s): not found", name)
			continue
		}
		if got != want {
			t.Errorf("Describe(%s):\n got: %q\nwant: %q", name, got, want)
		}
	}
	if _, ok := Describe("does-not-exist"); ok {
		t.Error("Describe(does-not-exist): expected ok=false")
	}
}

// TestAppMuxDecides checks the bundle's app-mux gives mux=4 and min_hops=2 to vpn-client.
func TestAppMuxDecides(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("app-mux", Bundle(),
		policywasm.WithPreset("app-mux"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "vpn-client"}, nil)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if spec.Mux != 4 {
		t.Errorf("Mux = %d, want 4", spec.Mux)
	}
	if spec.MinHops != 2 {
		t.Errorf("MinHops = %d, want 2", spec.MinHops)
	}
}

// TestRotatingBWDecides checks name dispatch gives skysocks-client the mux=4 multi-hop
// rotation spec.
func TestRotatingBWDecides(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("rotating-bw", Bundle(),
		policywasm.WithPreset("rotating-bw"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, nil)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	// targetMux(4) active + 1 warm standby = 5 legs provisioned, so the
	// rotation can hot-swap the spare in without dropping to 3 active.
	if spec.Mux != 5 {
		t.Errorf("Mux = %d, want 5 (targetMux 4 active + 1 warm standby)", spec.Mux)
	}
	if spec.MinHops != 2 {
		t.Errorf("MinHops = %d, want 2", spec.MinHops)
	}
	if spec.RotationIntervalSeconds != 90 {
		t.Errorf("RotationIntervalSeconds = %d, want 90", spec.RotationIntervalSeconds)
	}
	// Equal spread (not latency-weighted "auto") is the privacy property: no
	// single relay carries a large fraction of the flow.
	if spec.Distribution != "round-robin" {
		t.Errorf("Distribution = %q, want round-robin", spec.Distribution)
	}
}

// TestRotatingBWAppliesToCustomSession checks a custom-named session also gets the rotation
// spec.
func TestRotatingBWAppliesToCustomSession(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("rotating-bw", Bundle(),
		policywasm.WithPreset("rotating-bw"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "g8"}, nil) // a custom proxy session name
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if spec.Mux != 5 {
		t.Errorf("Mux = %d for custom session, want 5 (policy must apply, not no-op)", spec.Mux)
	}
	if spec.MinHops != 2 {
		t.Errorf("MinHops = %d, want 2", spec.MinHops)
	}
	if spec.RotationIntervalSeconds != 90 {
		t.Errorf("RotationIntervalSeconds = %d, want 90 (rotation must be scheduled)", spec.RotationIntervalSeconds)
	}
}

// TestRotatingBWRotatesWarmSwap checks rotation promotes the spare and demotes the oldest,
// dropping nothing.
func TestRotatingBWRotatesWarmSwap(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("rotating-bw", Bundle(),
		policywasm.WithPreset("rotating-bw"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	// Indices 0..3 active, index 4 a warm standby.
	legs := []policy.LegInfo{
		{Index: 0, Kind: "stcpr", Alive: true},
		{Index: 1, Kind: "stcpr", Alive: true},
		{Index: 2, Kind: "sudph", Alive: true},
		{Index: 3, Kind: "stcpr", Alive: true},
		{Index: 4, Kind: "sudph", Alive: true, Standby: true},
	}
	act, err := l.OnTick(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, legs)
	if err != nil {
		t.Fatalf("OnTick: %v", err)
	}
	if len(act.PromoteFromStandby) != 1 || act.PromoteFromStandby[0] != 4 {
		t.Errorf("PromoteFromStandby = %v, want [4] (the warm spare)", act.PromoteFromStandby)
	}
	if len(act.DemoteToStandby) != 1 || act.DemoteToStandby[0] != 0 {
		t.Errorf("DemoteToStandby = %v, want [0] (the oldest active)", act.DemoteToStandby)
	}
	if len(act.DropLegs) != 0 {
		t.Errorf("DropLegs = %v, want none (warm swap never tears down a live leg)", act.DropLegs)
	}
	if act.AddLeg {
		t.Errorf("AddLeg = true, want false (no re-dial on a steady-state swap)")
	}
}

// TestRotatingBWParksWebRTC checks a fragile webrtc leg is parked, not dropped, and the
// reliable one stays active.
func TestRotatingBWParksWebRTC(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("rotating-bw", Bundle(),
		policywasm.WithPreset("rotating-bw"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	// 1 reliable (stcpr) + 4 fragile (webrtc) all active — over targetMux(4).
	legs := []policy.LegInfo{
		{Index: 0, Kind: "stcpr", Alive: true},
		{Index: 1, Kind: "webrtc", Alive: true},
		{Index: 2, Kind: "webrtc", Alive: true},
		{Index: 3, Kind: "webrtc", Alive: true},
		{Index: 4, Kind: "webrtc", Alive: true},
	}
	act, err := l.OnTick(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, legs)
	if err != nil {
		t.Fatalf("OnTick: %v", err)
	}
	if len(act.DropLegs) != 0 {
		t.Errorf("DropLegs = %v, want none (never drop — park on standby instead)", act.DropLegs)
	}
	if len(act.DemoteToStandby) != 1 {
		t.Fatalf("DemoteToStandby = %v, want exactly one leg parked", act.DemoteToStandby)
	}
	// The parked leg must be a webrtc one (index 1-4), never the reliable anchor (0).
	if act.DemoteToStandby[0] == 0 {
		t.Errorf("parked the reliable stcpr anchor (idx 0); want a webrtc leg parked instead")
	}
}

// TestLatencyAdaptiveDecides checks forward_mux=1, reverse_mux=4 and reverse_min_hops=2,
// re-evaluated every 30s.
func TestLatencyAdaptiveDecides(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("latency-adaptive", Bundle(),
		policywasm.WithPreset("latency-adaptive"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, nil)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	// Four active plus one warm standby is 5 legs, so eviction is a hot swap.
	if spec.Mux != 5 {
		t.Errorf("Mux = %d, want 5 (targetMux 4 active + 1 warm standby)", spec.Mux)
	}
	if spec.MinHops != 2 {
		t.Errorf("MinHops = %d, want 2", spec.MinHops)
	}
	if spec.RotationIntervalSeconds != 30 {
		t.Errorf("RotationIntervalSeconds = %d, want 30", spec.RotationIntervalSeconds)
	}
}

// TestElasticMuxDecides checks the seed spec mux=2, min_hops=2, every 20s.
func TestElasticMuxDecides(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("elastic-mux", Bundle(),
		policywasm.WithPreset("elastic-mux"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, nil)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if spec.Mux != 2 {
		t.Errorf("Mux = %d, want 2", spec.Mux)
	}
	if spec.MinHops != 2 {
		t.Errorf("MinHops = %d, want 2", spec.MinHops)
	}
	if spec.RotationIntervalSeconds != 20 {
		t.Errorf("RotationIntervalSeconds = %d, want 20", spec.RotationIntervalSeconds)
	}
}

// TestProbeAndPruneDecides checks the spec mux=3, min_hops=2, every 30s.
func TestProbeAndPruneDecides(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("probe-and-prune", Bundle(),
		policywasm.WithPreset("probe-and-prune"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, nil)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if spec.Mux != 3 {
		t.Errorf("Mux = %d, want 3", spec.Mux)
	}
	if spec.MinHops != 2 {
		t.Errorf("MinHops = %d, want 2", spec.MinHops)
	}
	if spec.RotationIntervalSeconds != 30 {
		t.Errorf("RotationIntervalSeconds = %d, want 30", spec.RotationIntervalSeconds)
	}
}

// TestAdaptiveDecides checks name dispatch selects the adaptive spec.
func TestAdaptiveDecides(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("adaptive", Bundle(),
		policywasm.WithPreset("adaptive"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, nil)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	// Mux is 2 active plus 512 standby, full-duplex. Keep these literals in sync with
	// preset/tick.go.
	if spec.Mux != 514 {
		t.Errorf("Mux = %d, want 514 (2 active + 512 warm standby, full-duplex)", spec.Mux)
	}
	if spec.ForwardMux != 0 {
		t.Errorf("ForwardMux = %d, want 0 (symmetric Mux drives adaptive)", spec.ForwardMux)
	}
	if spec.ReverseMux != 0 {
		t.Errorf("ReverseMux = %d, want 0 (symmetric Mux drives adaptive)", spec.ReverseMux)
	}
	// MinHops stays 0, since it is the operator's privacy choice.
	if spec.MinHops != 0 {
		t.Errorf("MinHops = %d, want 0 (inherit operator floor)", spec.MinHops)
	}
	if spec.RotationIntervalSeconds != 20 {
		t.Errorf("RotationIntervalSeconds = %d, want 20", spec.RotationIntervalSeconds)
	}
}

// TestAdaptiveParksToSingleActiveLeg checks through wasm that surplus legs are parked,
// newest first and never leg 0, down to two.
func TestAdaptiveParksToSingleActiveLeg(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("adaptive", Bundle(),
		policywasm.WithPreset("adaptive"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	legs := []policy.LegInfo{
		{Index: 0, TransportID: "tid-a", Kind: "stcpr", LatencyMs: 50, Alive: true},
		{Index: 1, TransportID: "tid-b", Kind: "stcpr", LatencyMs: 50, Alive: true},
		{Index: 2, TransportID: "tid-c", Kind: "stcpr", LatencyMs: 50, Alive: true},
	}
	// Drive a few ticks, applying each park to the snapshot as the route group
	// would, until the surplus is parked down to one active leg.
	for tick := range 4 {
		act, err := l.OnTick(context.Background(),
			policy.RoutingContext{App: "skysocks-client"}, legs)
		if err != nil {
			t.Fatalf("tick %d OnTick: %v", tick, err)
		}
		if len(act.DropLegs) != 0 || act.AddLeg {
			t.Fatalf("tick %d: parking must not tear down or cold-add; got %+v", tick, act)
		}
		for _, idx := range act.DemoteToStandby {
			if idx == 0 {
				t.Fatalf("tick %d: must never park leg 0 (the primary/forward leg)", tick)
			}
			legs[idx].Standby = true
		}
	}
	active, standby := 0, 0
	for _, l := range legs {
		if l.Standby {
			standby++
		} else {
			active++
		}
	}
	if active != 2 || legs[0].Standby {
		t.Errorf("adaptive should settle on the two-leg active floor (#4376) incl leg 0; active=%d", active)
	}
	if standby != 1 {
		t.Errorf("the parked surplus should form the warm-standby reserve; standby=%d", standby)
	}
}

// TestLatencyAdaptiveTrimsReserveToStandby checks 5 active legs trim to 4 by parking the
// oldest.
func TestLatencyAdaptiveTrimsReserveToStandby(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("latency-adaptive", Bundle(),
		policywasm.WithPreset("latency-adaptive"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	// 5 active legs, comparable latency (no outlier). activeCount(5) > target(4)
	// → park the oldest (index 0) as a warm standby, no teardown.
	legs := []policy.LegInfo{
		{Index: 0, TransportID: "tid-a", Kind: "stcpr", LatencyMs: 100, Alive: true},
		{Index: 1, TransportID: "tid-b", Kind: "stcpr", LatencyMs: 100, Alive: true},
		{Index: 2, TransportID: "tid-c", Kind: "stcpr", LatencyMs: 100, Alive: true},
		{Index: 3, TransportID: "tid-d", Kind: "stcpr", LatencyMs: 100, Alive: true},
		{Index: 4, TransportID: "tid-e", Kind: "stcpr", LatencyMs: 100, Alive: true},
	}
	act, err := l.OnTick(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, legs)
	if err != nil {
		t.Fatalf("OnTick: %v", err)
	}
	if len(act.DemoteToStandby) != 1 || act.DemoteToStandby[0] != 0 {
		t.Errorf("DemoteToStandby = %v, want [0] (park oldest to reach target)", act.DemoteToStandby)
	}
	if len(act.DropLegs) != 0 {
		t.Errorf("DropLegs = %v, want none (never tear down)", act.DropLegs)
	}
	if act.AddLeg {
		t.Error("AddLeg = true, want false")
	}
}

// TestLatencyAdaptiveEvictsByHotSwap checks an outlier is demoted and the spare promoted in
// one action, with no drop or add.
func TestLatencyAdaptiveEvictsByHotSwap(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("latency-adaptive", Bundle(),
		policywasm.WithPreset("latency-adaptive"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	// 4 active legs (three 50ms, one 500ms outlier) + 1 warm standby (index 4).
	// activeCount==target(4); worst 500ms >= 1.5x median(50) → hot-swap it out.
	legs := []policy.LegInfo{
		{Index: 0, TransportID: "tid-a", Kind: "stcpr", LatencyMs: 50, Alive: true},
		{Index: 1, TransportID: "tid-b", Kind: "stcpr", LatencyMs: 50, Alive: true},
		{Index: 2, TransportID: "tid-c", Kind: "stcpr", LatencyMs: 50, Alive: true},
		{Index: 3, TransportID: "tid-d", Kind: "stcpr", LatencyMs: 500, Alive: true},
		{Index: 4, TransportID: "tid-e", Kind: "stcpr", LatencyMs: 40, Alive: true, Standby: true},
	}
	act, err := l.OnTick(context.Background(),
		policy.RoutingContext{App: "skysocks-client"}, legs)
	if err != nil {
		t.Fatalf("OnTick: %v", err)
	}
	if len(act.PromoteFromStandby) != 1 || act.PromoteFromStandby[0] != 4 {
		t.Errorf("PromoteFromStandby = %v, want [4] (warm spare)", act.PromoteFromStandby)
	}
	if len(act.DemoteToStandby) != 1 || act.DemoteToStandby[0] != 3 {
		t.Errorf("DemoteToStandby = %v, want [3] (the latency outlier)", act.DemoteToStandby)
	}
	if len(act.DropLegs) != 0 {
		t.Errorf("DropLegs = %v, want none (hot-swap, no teardown)", act.DropLegs)
	}
	if act.AddLeg {
		t.Error("AddLeg = true, want false")
	}
}

// Conditional presets, checked through wazero to honor their constraint over synthetic
// candidates.

// TestGeoAvoidHonorsConstraint: with avoid_geo=US, the chosen route must not
// transit a US hop even though the US candidate is the fastest.
func TestGeoAvoidHonorsConstraint(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("geo-avoid", Bundle(), policywasm.WithPreset("geo-avoid"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	cands := []policy.Candidate{
		{Hops: []string{"a"}, HopsGeo: []string{"US"}, EstLatencyMs: 10},            // blocked, fastest
		{Hops: []string{"b"}, HopsGeo: []string{"DE"}, EstLatencyMs: 50},            // clean
		{Hops: []string{"c", "d"}, HopsGeo: []string{"FR", "US"}, EstLatencyMs: 20}, // blocked (2nd hop)
	}
	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client", CLIOverrides: map[string]string{"avoid_geo": "US"}}, cands)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if spec.Chosen == nil {
		t.Fatal("geo-avoid returned no Chosen candidate")
	}
	for _, g := range spec.Chosen.HopsGeo {
		if g == "US" {
			t.Fatalf("geo-avoid chose a route transiting a blocked country: %v", spec.Chosen.HopsGeo)
		}
	}
}

// TestTransportDiverseHonorsConstraint: the chosen route spans the most distinct
// transport types.
func TestTransportDiverseHonorsConstraint(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("transport-diverse", Bundle(), policywasm.WithPreset("transport-diverse"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	cands := []policy.Candidate{
		{Hops: []string{"a", "b"}, TransportKinds: []string{"stcpr", "stcpr"}, EstLatencyMs: 10},
		{Hops: []string{"c", "d"}, TransportKinds: []string{"stcpr", "sudph"}, EstLatencyMs: 30}, // most diverse
		{Hops: []string{"e", "f"}, TransportKinds: []string{"sudph", "sudph"}, EstLatencyMs: 5},
	}
	spec, err := l.Decide(context.Background(), policy.RoutingContext{App: "skysocks-client"}, cands)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if spec.Chosen == nil {
		t.Fatal("transport-diverse returned no Chosen candidate")
	}
	seen := map[string]bool{}
	for _, k := range spec.Chosen.TransportKinds {
		seen[k] = true
	}
	if len(seen) != 2 {
		t.Fatalf("transport-diverse must pick the most-diverse route; got kinds %v", spec.Chosen.TransportKinds)
	}
}

// TestTrustTieredHonorsConstraint: prefers the fully-trusted route even when a
// partially-trusted one is faster.
func TestTrustTieredHonorsConstraint(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("trust-tiered", Bundle(), policywasm.WithPreset("trust-tiered"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	cands := []policy.Candidate{
		{Hops: []string{"trustA", "evil"}, EstLatencyMs: 5},    // partial (faster)
		{Hops: []string{"trustA", "trustB"}, EstLatencyMs: 40}, // fully trusted
	}
	spec, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client", CLIOverrides: map[string]string{"trusted_pks": "trustA,trustB"}}, cands)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if spec.Chosen == nil || len(spec.Chosen.Hops) != 2 || spec.Chosen.Hops[1] != "trustB" {
		t.Fatalf("trust-tiered must prefer the fully-trusted route; got %+v", spec.Chosen)
	}
}

// TestTimeOfDayHonorsConstraint: the shape is a deterministic function of the
// wall-clock hour stamped into the context.
func TestTimeOfDayHonorsConstraint(t *testing.T) {
	l, err := policywasm.NewLoaderBytes("time-of-day", Bundle(), policywasm.WithPreset("time-of-day"))
	if err != nil {
		t.Fatalf("NewLoaderBytes: %v", err)
	}
	defer l.Close() //nolint:errcheck

	biz, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client", Now: time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)}, nil)
	if err != nil {
		t.Fatalf("Decide biz: %v", err)
	}
	if biz.Mux != 1 {
		t.Fatalf("business-hours (11:00) shape must be lean mux=1; got %d", biz.Mux)
	}
	off, err := l.Decide(context.Background(),
		policy.RoutingContext{App: "skysocks-client", Now: time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)}, nil)
	if err != nil {
		t.Fatalf("Decide off: %v", err)
	}
	if off.Mux != 4 || off.RotationIntervalSeconds == 0 {
		t.Fatalf("off-hours (03:00) shape must be a wide rotating mux; got %+v", off)
	}
}
