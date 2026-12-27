package store

import (
	"context"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// buildDenseGraph makes a layered mesh of 6 nodes a layer, with adjacent layers fully linked,
// to reproduce the BFS branching blow-up.
func buildDenseGraph(tb testing.TB, layers int) (*Graph, cipher.PubKey, cipher.PubKey) {
	tb.Helper()
	const width = 6
	m := newMockStore()
	pk := make([][]cipher.PubKey, layers)
	for l := range layers {
		pk[l] = make([]cipher.PubKey, width)
		for w := range width {
			p, _ := cipher.GenerateKeyPair()
			pk[l][w] = p
		}
	}
	for l := 0; l < layers-1; l++ {
		for a := range width {
			for b := range width {
				m.SaveEntry(pk[l][a], pk[l+1][b], true)
			}
		}
	}
	src := pk[0][0]
	dst := pk[layers-1][0]
	g, err := NewGraph(context.Background(), m, src)
	if err != nil {
		tb.Fatal(err)
	}
	return g, src, dst
}

func BenchmarkStreamRoutesDense(b *testing.B) {
	g, src, dst := buildDenseGraph(b, 5) // 5 layers × 6 wide → many 4-hop paths
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n := 0
		if err := g.StreamRoutes(context.Background(), src, dst, 0, 6, func(routing.Route) bool {
			n++
			return n < 2048
		}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkGetRouteWeightedUncached is the raw per-request search cost — what
// the route-finder paid on EVERY repeated request before the per-graph memo.
func BenchmarkGetRouteWeightedUncached(b *testing.B) {
	g, src, dst := buildDenseGraph(b, 5)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.computeRouteWeighted(context.Background(), src, dst, 0, 6, 5, true); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkGetRouteWeightedCached is the fleet's pattern of one request repeated on one graph.
// Every request after the first is a memo hit.
func BenchmarkGetRouteWeightedCached(b *testing.B) {
	g, src, dst := buildDenseGraph(b, 5)
	if _, err := g.GetRouteWeighted(context.Background(), src, dst, 0, 6, 5, true); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.GetRouteWeighted(context.Background(), src, dst, 0, 6, 5, true); err != nil {
			b.Fatal(err)
		}
	}
}
