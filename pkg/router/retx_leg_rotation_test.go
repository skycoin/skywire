// Package router pkg/router/retx_leg_rotation_test.go c2-net-routing
package router

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestResendTriesEveryLegBeforeRepeating checks that a sequence the receiver
// keeps asking for is resent on every ready leg in turn. Avoiding only the leg
// of the previous send let two fast legs that no longer delivered take turns,
// so the live slow leg was never tried and the frontier wedged until the
// sender's liveness prune removed the dead legs.
func TestResendTriesEveryLegBeforeRepeating(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 3)
	rg.mux.sackEnabled = true
	// Legs 0 and 1 are fast and dead toward the receiver, leg 2 is slow and live.
	mts[0].SetLatency(10)
	mts[1].SetLatency(20)
	mts[2].SetLatency(300)

	const seq = 89
	rg.mux.retxBuf.Store(seq, []byte("frontier"), mts[0].Entry.ID)
	used := map[uuid.UUID]bool{}
	for range len(mts) {
		require.NoError(t, rg.resendSeqs([]uint32{seq}))
		used[rg.mux.retxLastTp(seq)] = true
	}
	require.True(t, used[mts[2].Entry.ID], "the only live leg was never tried: %v", used)
}
