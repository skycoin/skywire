// Package router pkg/router/leg_first_sample_test.go c2-net-routing
package router

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDataProgressSkipsLegWithoutBaseline checks a newly joined leg is not pruned on its
// first pass, and is pruned if still silent a pass later.
func TestDataProgressSkipsLegWithoutBaseline(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 3)
	rg.standbyNewLegs = true // a promoting engine: black holes are pruned, not parked

	rg.legDataProgressServiceFn(0) // seed the per-leg recv snapshot
	fresh := mts[2].Entry.ID
	rg.legLivenessMu.Lock()
	delete(rg.legRecvSnap, fresh) // leg 2 joined after the seed
	rg.legLivenessMu.Unlock()

	rg.mux.recordPayload(0, 8<<20)
	rg.mux.recordPayload(1, 6<<20)
	rg.legDataProgressServiceFn(0)
	_, tp := rg.legByID(fresh)
	require.NotNil(t, tp, "a leg on its first sample was pruned")

	rg.mux.recordPayload(0, 8<<20)
	rg.mux.recordPayload(1, 8<<20)
	rg.legDataProgressServiceFn(0)
	_, tp = rg.legByID(fresh)
	require.Nil(t, tp, "a leg that delivers nothing once it has a baseline is still pruned")
}
