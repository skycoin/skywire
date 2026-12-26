// Unit tests for the disjoint-mux helpers behind the mux loop and fetchBestRoutes filter.
package router

import (
	"testing"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

func mustPK(t *testing.T) cipher.PubKey {
	t.Helper()
	pk, _ := cipher.GenerateKeyPair()
	return pk
}

func hop(from, to cipher.PubKey) routing.Hop {
	return routing.Hop{TpID: uuid.New(), From: from, To: to}
}

func TestPathTouchesIntermediate_EmptyAndDirect(t *testing.T) {
	src := mustPK(t)
	dst := mustPK(t)
	exclude := map[cipher.PubKey]struct{}{
		mustPK(t): {},
	}

	// Empty path: cannot touch anything.
	if pathTouchesIntermediate(nil, exclude) {
		t.Error("empty path: expected false, got true")
	}

	// Direct 1-hop path src->dst: only the endpoints exist, no
	// intermediates, so even a non-empty exclude set must not match.
	direct := []routing.Hop{hop(src, dst)}
	if pathTouchesIntermediate(direct, exclude) {
		t.Error("direct 1-hop: expected false (no intermediates), got true")
	}
}

func TestPathTouchesIntermediate_ExcludedIntermediateHit(t *testing.T) {
	src := mustPK(t)
	mid := mustPK(t)
	dst := mustPK(t)

	// 2-hop src->mid->dst with mid in the exclude set.
	path := []routing.Hop{hop(src, mid), hop(mid, dst)}
	exclude := map[cipher.PubKey]struct{}{mid: {}}

	if !pathTouchesIntermediate(path, exclude) {
		t.Error("2-hop with excluded intermediate: expected true, got false")
	}
}

func TestPathTouchesIntermediate_DestinationNotIntermediate(t *testing.T) {
	src := mustPK(t)
	mid := mustPK(t)
	dst := mustPK(t)

	// 2-hop path; if dst is in the exclude set, we should NOT flag
	// it — dst is the endpoint, not an intermediate.
	path := []routing.Hop{hop(src, mid), hop(mid, dst)}
	exclude := map[cipher.PubKey]struct{}{dst: {}}

	if pathTouchesIntermediate(path, exclude) {
		t.Error("dst in exclude set: expected false (dst is endpoint, not intermediate), got true")
	}
}

func TestPickDisjointPath_NoExcludeReturnsFirst(t *testing.T) {
	src := mustPK(t)
	mid1 := mustPK(t)
	mid2 := mustPK(t)
	dst := mustPK(t)

	fwd := [][]routing.Hop{
		{hop(src, mid1), hop(mid1, dst)},
		{hop(src, mid2), hop(mid2, dst)},
	}
	rev := [][]routing.Hop{
		{hop(dst, mid1), hop(mid1, src)},
		{hop(dst, mid2), hop(mid2, src)},
	}

	f, r, ok := pickDisjointPath(fwd, rev, nil, nil, nil, nil)
	if !ok {
		t.Fatal("no-exclude: expected ok=true")
	}
	if f[0].To != mid1 {
		t.Errorf("no-exclude: expected first path (mid1), got %v", f[0].To)
	}
	_ = r
}

func TestPickDisjointPath_SkipsExcludedIntermediate(t *testing.T) {
	src := mustPK(t)
	mid1 := mustPK(t)
	mid2 := mustPK(t)
	mid3 := mustPK(t)
	dst := mustPK(t)

	// Three candidate routes: via mid1, mid2, mid3.
	// Exclude mid1 + mid2 → only mid3's path remains.
	fwd := [][]routing.Hop{
		{hop(src, mid1), hop(mid1, dst)},
		{hop(src, mid2), hop(mid2, dst)},
		{hop(src, mid3), hop(mid3, dst)},
	}
	rev := [][]routing.Hop{
		{hop(dst, mid1), hop(mid1, src)},
		{hop(dst, mid2), hop(mid2, src)},
		{hop(dst, mid3), hop(mid3, src)},
	}

	f, _, ok := pickDisjointPath(fwd, rev, []cipher.PubKey{mid1, mid2}, nil, nil, nil)
	if !ok {
		t.Fatal("exclude mid1+mid2 with mid3 available: expected ok=true")
	}
	if f[0].To != mid3 {
		t.Errorf("exclude mid1+mid2: expected mid3 path, got %v", f[0].To)
	}
}

func TestPickDisjointPath_AllExcluded(t *testing.T) {
	src := mustPK(t)
	mid1 := mustPK(t)
	mid2 := mustPK(t)
	dst := mustPK(t)

	fwd := [][]routing.Hop{
		{hop(src, mid1), hop(mid1, dst)},
		{hop(src, mid2), hop(mid2, dst)},
	}
	rev := [][]routing.Hop{
		{hop(dst, mid1), hop(mid1, src)},
		{hop(dst, mid2), hop(mid2, src)},
	}

	_, _, ok := pickDisjointPath(fwd, rev, []cipher.PubKey{mid1, mid2}, nil, nil, nil)
	if ok {
		t.Error("all paths excluded: expected ok=false")
	}
}

func TestPickDisjointPath_ReverseAlsoFiltered(t *testing.T) {
	src := mustPK(t)
	midF := mustPK(t)
	midR := mustPK(t)
	dst := mustPK(t)

	// Forward via midF, reverse via midR. Excluding midR must reject the pair.
	fwd := [][]routing.Hop{
		{hop(src, midF), hop(midF, dst)},
	}
	rev := [][]routing.Hop{
		{hop(dst, midR), hop(midR, src)},
	}

	_, _, ok := pickDisjointPath(fwd, rev, []cipher.PubKey{midR}, nil, nil, nil)
	if ok {
		t.Error("midR excluded but in reverse path: expected ok=false")
	}
}

func TestIntermediatesOfHops(t *testing.T) {
	src := mustPK(t)
	mid1 := mustPK(t)
	mid2 := mustPK(t)
	dst := mustPK(t)

	cases := []struct {
		name string
		hops []routing.Hop
		want []cipher.PubKey
	}{
		{
			name: "empty",
			hops: nil,
			want: nil,
		},
		{
			name: "direct 1-hop",
			hops: []routing.Hop{hop(src, dst)},
			want: nil,
		},
		{
			name: "2-hop",
			hops: []routing.Hop{hop(src, mid1), hop(mid1, dst)},
			want: []cipher.PubKey{mid1},
		},
		{
			name: "3-hop",
			hops: []routing.Hop{hop(src, mid1), hop(mid1, mid2), hop(mid2, dst)},
			want: []cipher.PubKey{mid1, mid2},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := intermediatesOfHops(c.hops, src, dst)
			if len(got) != len(c.want) {
				t.Fatalf("%s: want %d intermediates, got %d (%v)", c.name, len(c.want), len(got), got)
			}
			for i, pk := range got {
				if pk != c.want[i] {
					t.Errorf("%s: index %d want %v got %v", c.name, i, c.want[i], pk)
				}
			}
		})
	}
}

func TestPathLatencyScore_KnownAndUnknown(t *testing.T) {
	src := mustPK(t)
	mid := mustPK(t)
	dst := mustPK(t)

	h1 := hop(src, mid)
	h2 := hop(mid, dst)

	// All hops known: score is the simple sum.
	lat := map[uuid.UUID]float64{h1.TpID: 50, h2.TpID: 30}
	score := pathLatencyScore([]routing.Hop{h1, h2}, func(id uuid.UUID) float64 { return lat[id] }, nil, nil)
	if score != 80.0 {
		t.Errorf("known-only: want 80.0, got %.1f", score)
	}

	// One unknown hop (latency 0) gets a 1000ms penalty so known-good paths outrank it.
	lat2 := map[uuid.UUID]float64{h1.TpID: 50}
	score2 := pathLatencyScore([]routing.Hop{h1, h2}, func(id uuid.UUID) float64 { return lat2[id] }, nil, nil)
	if score2 != 1050.0 {
		t.Errorf("one-unknown: want 1050.0 (50 known + 1000 unknown penalty), got %.1f", score2)
	}
}

func TestPickDisjointPath_LatencyRanking(t *testing.T) {
	src := mustPK(t)
	midFast := mustPK(t)
	midSlow := mustPK(t)
	dst := mustPK(t)

	// Both pass the filter, the slow one first. Latency rank must pick the second.
	hSlow := hop(src, midSlow)
	hSlowToDst := hop(midSlow, dst)
	hFast := hop(src, midFast)
	hFastToDst := hop(midFast, dst)

	fwd := [][]routing.Hop{
		{hSlow, hSlowToDst},
		{hFast, hFastToDst},
	}
	rev := [][]routing.Hop{
		{hop(dst, midSlow), hop(midSlow, src)},
		{hop(dst, midFast), hop(midFast, src)},
	}

	latency := map[uuid.UUID]float64{
		hSlow.TpID: 300, hSlowToDst.TpID: 250, // 550ms via slow
		hFast.TpID: 40, hFastToDst.TpID: 30, // 70ms via fast
	}
	// Reverse legs get the same per-tp latency lookup; the slow
	// intermediate path scores worse regardless.
	for _, p := range rev[0] {
		latency[p.TpID] = 300
	}
	for _, p := range rev[1] {
		latency[p.TpID] = 40
	}

	f, _, ok := pickDisjointPath(fwd, rev, nil, func(id uuid.UUID) float64 { return latency[id] }, nil, nil)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if f[0].To != midFast {
		t.Errorf("expected ranker to pick fast intermediate (%v), got %v", midFast, f[0].To)
	}
}

func TestPickDisjointPath_LatencyRankingWithExclude(t *testing.T) {
	// The ranker must skip the excluded candidate and prefer fast over slow.
	src := mustPK(t)
	midBad := mustPK(t)
	midSlow := mustPK(t)
	midFast := mustPK(t)
	dst := mustPK(t)

	fwd := [][]routing.Hop{
		{hop(src, midBad), hop(midBad, dst)},
		{hop(src, midSlow), hop(midSlow, dst)},
		{hop(src, midFast), hop(midFast, dst)},
	}
	rev := [][]routing.Hop{
		{hop(dst, midBad), hop(midBad, src)},
		{hop(dst, midSlow), hop(midSlow, src)},
		{hop(dst, midFast), hop(midFast, src)},
	}

	// Assign latencies: bad (excluded, irrelevant), slow, fast.
	latency := map[uuid.UUID]float64{}
	for _, p := range append(fwd[1], rev[1]...) {
		latency[p.TpID] = 250
	}
	for _, p := range append(fwd[2], rev[2]...) {
		latency[p.TpID] = 40
	}

	f, _, ok := pickDisjointPath(fwd, rev, []cipher.PubKey{midBad}, func(id uuid.UUID) float64 { return latency[id] }, nil, nil)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if f[0].To != midFast {
		t.Errorf("expected fast (%v) post-exclude, got %v", midFast, f[0].To)
	}
}

func TestPickDisjointPath_NoLatencyRankerLegacyBehavior(t *testing.T) {
	// With nil latencyFor, the first acceptable candidate is returned.
	src := mustPK(t)
	mid1 := mustPK(t)
	mid2 := mustPK(t)
	dst := mustPK(t)

	fwd := [][]routing.Hop{
		{hop(src, mid1), hop(mid1, dst)},
		{hop(src, mid2), hop(mid2, dst)},
	}
	rev := [][]routing.Hop{
		{hop(dst, mid1), hop(mid1, src)},
		{hop(dst, mid2), hop(mid2, src)},
	}

	// The exclude set only makes the function iterate. mid1 is not in it, so [0] passes.
	f, _, ok := pickDisjointPath(fwd, rev, []cipher.PubKey{mustPK(t)}, nil, nil, nil)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if f[0].To != mid1 {
		t.Errorf("nil-ranker + non-empty exclude: want first acceptable (mid1), got %v", f[0].To)
	}
}

func TestPickDisjointPath_AsymmetricForwardReverse(t *testing.T) {
	// Directions are ranked independently, so pick fwd[1] and rev[0] even though index-paired
	// sums tie.
	src := mustPK(t)
	midFastFwd := mustPK(t)
	midSlowFwd := mustPK(t)
	midFastRev := mustPK(t)
	midSlowRev := mustPK(t)
	dst := mustPK(t)

	hSlowFwd0 := hop(src, midSlowFwd)
	hSlowFwd1 := hop(midSlowFwd, dst)
	hFastFwd0 := hop(src, midFastFwd)
	hFastFwd1 := hop(midFastFwd, dst)
	hFastRev0 := hop(dst, midFastRev)
	hFastRev1 := hop(midFastRev, src)
	hSlowRev0 := hop(dst, midSlowRev)
	hSlowRev1 := hop(midSlowRev, src)

	fwd := [][]routing.Hop{
		{hSlowFwd0, hSlowFwd1}, // index 0 slow
		{hFastFwd0, hFastFwd1}, // index 1 fast
	}
	rev := [][]routing.Hop{
		{hFastRev0, hFastRev1}, // index 0 fast
		{hSlowRev0, hSlowRev1}, // index 1 slow
	}

	latency := map[uuid.UUID]float64{
		hSlowFwd0.TpID: 300, hSlowFwd1.TpID: 300, // 600ms total
		hFastFwd0.TpID: 30, hFastFwd1.TpID: 30, // 60ms total
		hFastRev0.TpID: 30, hFastRev1.TpID: 30, // 60ms total
		hSlowRev0.TpID: 300, hSlowRev1.TpID: 300, // 600ms total
	}

	f, r, ok := pickDisjointPath(fwd, rev, nil, func(id uuid.UUID) float64 { return latency[id] }, nil, nil)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if f[0].To != midFastFwd {
		t.Errorf("forward: expected midFastFwd (%v), got %v", midFastFwd, f[0].To)
	}
	if r[0].To != midFastRev {
		t.Errorf("reverse: expected midFastRev (%v), got %v", midFastRev, r[0].To)
	}
}

func TestPickDisjointPath_AsymmetricExcludeIntersection(t *testing.T) {
	// Exclude applies per direction, so if every reverse path touches it, ok is false.
	src := mustPK(t)
	mid := mustPK(t)
	dst := mustPK(t)

	// Forward has one good option (no excluded intermediate).
	fwd := [][]routing.Hop{
		{hop(src, mustPK(t)), hop(mustPK(t), dst)},
	}
	// Reverse: every candidate touches `mid` (which is excluded).
	rev := [][]routing.Hop{
		{hop(dst, mid), hop(mid, src)},
		{hop(dst, mid), hop(mid, src)},
	}

	_, _, ok := pickDisjointPath(fwd, rev, []cipher.PubKey{mid}, nil, nil, nil)
	if ok {
		t.Error("expected ok=false when every reverse candidate touches exclude set")
	}
}

// TestTransportTypeCostBiasesRanking checks a slow type (webrtc) scores worse than stcpr at
// equal RTT.
func TestTransportTypeCostBiasesRanking(t *testing.T) {
	// stcpr is free; webrtc carries a throughput penalty.
	if transportTypeCostMs("stcpr") != 0 {
		t.Errorf("stcpr cost = %v, want 0", transportTypeCostMs("stcpr"))
	}
	if transportTypeCostMs("squicr") != 0 {
		t.Errorf("squicr cost = %v, want 0", transportTypeCostMs("squicr"))
	}
	if !(transportTypeCostMs("webrtc") > transportTypeCostMs("sudph")) {
		t.Error("webrtc should cost more than sudph")
	}
	if !(transportTypeCostMs("sudph") > transportTypeCostMs("stcpr")) {
		t.Error("sudph should cost more than stcpr")
	}

	// Same RTT on both hops; only the transport type differs. The typeFor-aware
	// score must rank the stcpr hop below (better than) the webrtc hop.
	h := routing.Hop{TpID: uuid.New()}
	latSame := func(uuid.UUID) float64 { return 100 }
	typeStcpr := func(uuid.UUID) string { return "stcpr" }
	typeWebrtc := func(uuid.UUID) string { return "webrtc" }
	sFast := pathLatencyScore([]routing.Hop{h}, latSame, typeStcpr, nil)
	sSlow := pathLatencyScore([]routing.Hop{h}, latSame, typeWebrtc, nil)
	if !(sFast < sSlow) {
		t.Errorf("stcpr score %v should be < webrtc score %v at equal RTT", sFast, sSlow)
	}
	// And nil typeFor is back-compat: RTT only, no type term.
	if got := pathLatencyScore([]routing.Hop{h}, latSame, nil, nil); got != 100 {
		t.Errorf("nil typeFor score = %v, want 100 (RTT only)", got)
	}
}

// TestTransportCostMsMeasuredOverridesType checks measured throughput decides cost whatever
// the type, with the type prior otherwise.
func TestTransportCostMsMeasuredOverridesType(t *testing.T) {
	// No measurement → type prior.
	if transportCostMs("stcpr", 0) != transportTypeCostMs("stcpr") {
		t.Error("unmeasured stcpr should use the type prior")
	}
	if transportCostMs("webrtc", 0) != transportTypeCostMs("webrtc") {
		t.Error("unmeasured webrtc should use the type prior")
	}
	// Measured FAST webrtc beats measured SLOW stcpr (evidence over type).
	fastWebrtc := transportCostMs("webrtc", 40_000_000) // ~320 Mbps
	slowStcpr := transportCostMs("stcpr", 30_000)       // ~240 Kbps
	if !(fastWebrtc < slowStcpr) {
		t.Errorf("measured-fast webrtc (%v) should cost less than measured-slow stcpr (%v)", fastWebrtc, slowStcpr)
	}
	if fastWebrtc != 0 {
		t.Errorf("a multi-MB/s link should score 0, got %v", fastWebrtc)
	}
	if slowStcpr != 400 {
		t.Errorf("a sub-400Kbps link should score worst (400), got %v", slowStcpr)
	}
}

// hopVia builds a hop whose first-hop transport is tpID (so a candidate's
// disjointness at the source can be asserted deterministically).
func hopVia(tpID uuid.UUID, from, to cipher.PubKey) routing.Hop {
	return routing.Hop{TpID: tpID, From: from, To: to}
}

// TestFilterDisjointFirstHop checks candidates sharing a sibling's first hop are dropped,
// since the finder ignores ExcludeTransportIDs.
func TestFilterDisjointFirstHop(t *testing.T) {
	src := mustPK(t)
	mid := mustPK(t)
	dst := mustPK(t)

	shared := uuid.New() // the direct stcpr a sibling already occupies
	altDirect := uuid.New()
	viaMid := uuid.New()

	directShared := []routing.Hop{hopVia(shared, src, dst)}
	directAlt := []routing.Hop{hopVia(altDirect, src, dst)}
	multihop := []routing.Hop{hopVia(viaMid, src, mid), hop(mid, dst)}

	t.Run("empty exclude returns input unchanged", func(t *testing.T) {
		in := [][]routing.Hop{directShared, multihop}
		got := filterDisjointFirstHop(in, nil)
		if len(got) != 2 {
			t.Fatalf("no exclusions: want all %d candidate(s) kept, got %d", len(in), len(got))
		}
	})

	t.Run("drops shared first-hop, keeps disjoint", func(t *testing.T) {
		in := [][]routing.Hop{directShared, directAlt, multihop}
		got := filterDisjointFirstHop(in, []uuid.UUID{shared})
		if len(got) != 2 {
			t.Fatalf("want 2 disjoint candidate(s), got %d", len(got))
		}
		for _, p := range got {
			if firstHopTransportExcluded(p, []uuid.UUID{shared}) {
				t.Errorf("kept a candidate that reuses the excluded first hop %s", p[0].TpID)
			}
		}
	})

	t.Run("all shared -> empty (caller falls back)", func(t *testing.T) {
		// Every candidate shares the one first hop, so the filter returns empty for the dialer to
		// concede.
		in := [][]routing.Hop{directShared, directShared}
		got := filterDisjointFirstHop(in, []uuid.UUID{shared})
		if len(got) != 0 {
			t.Fatalf("all candidates shared: want empty, got %d", len(got))
		}
	})

	t.Run("firstHopTransportExcluded direct and multihop", func(t *testing.T) {
		if !firstHopTransportExcluded(directShared, []uuid.UUID{shared}) {
			t.Error("direct route over the excluded tp should be reported excluded")
		}
		if firstHopTransportExcluded(directAlt, []uuid.UUID{shared}) {
			t.Error("direct route over a different tp must not be reported excluded")
		}
		if firstHopTransportExcluded(multihop, []uuid.UUID{shared}) {
			t.Error("multihop leaving over a different first hop must not be reported excluded")
		}
		if !firstHopTransportExcluded(multihop, []uuid.UUID{viaMid}) {
			t.Error("multihop whose first hop IS excluded should be reported excluded")
		}
	})
}
