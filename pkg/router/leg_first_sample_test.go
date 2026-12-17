// Package router pkg/router/leg_first_sample_test.go c2-net-routing
package router

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDataProgressSkipsLegWithoutBaseline checks that a leg that joined since
// the last data-progress sample is not pruned as a black hole on its first
// pass. It has no baseline, so its zero delta measured nothing. Under adaptive
// a re-homed pool chain was pruned this way every few seconds, split back out
// and re-homed again. A leg that still delivers nothing a pass later is pruned.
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
