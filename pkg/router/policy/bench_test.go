// Package policy pkg/router/policy/bench_test.go c2-net-routing — perf budget
//
// Benchmarks that the Indonesia-Friday policy stays well within the 50ms per-dial budget.
package policy

import (
	"context"
	"testing"
)

func BenchmarkFridayPolicy(b *testing.B) {
	clock := &fakeClock{now: fridayAt(17)}
	eval, err := NewEvaluator("bench.star", indonesiaFridayPolicy, WithClock(clock))
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	rctx := RoutingContext{App: "skychat"}
	cs := []Candidate{candidateThroughID, candidateThroughUSFastest, candidateThroughEU}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = eval.Decide(ctx, rctx, cs) //nolint:errcheck
	}
}
