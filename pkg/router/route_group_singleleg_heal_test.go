package router

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// TestSoleLegExcludeHops verifies the replacement dial is steered off the current
// leg's intermediate PKs (so the finder cannot re-pick the same black-holing path).
func TestSoleLegExcludeHops(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 1)
	src := rg.desc.SrcPK()
	dst := rg.desc.DstPK()
	mid, _ := cipher.GenerateKeyPair()

	rg.SetForwardHops([]routing.Hop{
		{TpID: mts[0].Entry.ID, From: src, To: mid},
		{TpID: uuid.New(), From: mid, To: dst},
	})

	rg.mu.Lock()
	excl := rg.soleLegExcludeHopsLocked()
	rg.mu.Unlock()
	require.Equal(t, []string{mid.String()}, excl, "exclude the sole leg's intermediate, not the destination")
}

// TestLegLivenessSwapsSoleBlackHoledLeg checks a sole black-holing leg is probed and swapped
// for a disjoint replacement.
func TestLegLivenessSwapsSoleBlackHoledLeg(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 1)
	deadID := mts[0].Entry.ID
	src := rg.desc.SrcPK()
	dst := rg.desc.DstPK()
	mid, _ := cipher.GenerateKeyPair()

	rg.SetForwardHops([]routing.Hop{
		{TpID: deadID, From: src, To: mid},
		{TpID: uuid.New(), From: mid, To: dst},
	})

	var mu sync.Mutex
	var gotExcl []string
	var addCalls int
	var replID uuid.UUID

	// Model a live disjoint replacement leg coming up on each self-heal add.
	rg.selfHealAdd = func(excludeHops []string) {
		tpID := uuid.New()
		fwd := routing.ForwardRule(DefaultRouteKeepAlive, routing.RouteID(500), routing.RouteID(600), tpID, dst, src, 1, 2) //nolint:gosec
		rvs := routing.ConsumeRule(DefaultRouteKeepAlive, routing.RouteID(600), src, dst, 2, 1)                             //nolint:gosec
		rg.rt.SaveRule(fwd)                                                                                                 //nolint:errcheck,gosec
		rg.rt.SaveRule(rvs)                                                                                                 //nolint:errcheck,gosec
		conn := newWorkingTransport()
		mt := transport.NewManagedTransportForTest(conn)
		mt.Entry = transport.Entry{ID: tpID, Type: "test"}

		rg.mu.Lock()
		rg.appendLegLocked(fwd, rvs, mt)
		rg.mux.growLegs(len(rg.legs))
		rg.mux.markLegReady(len(rg.legs) - 1)
		rg.mux.rebuildWeights(rg.legs)
		rg.mu.Unlock()

		mu.Lock()
		addCalls++
		gotExcl = excludeHops
		replID = tpID
		mu.Unlock()
	}

	// The sole leg never echoes, so the swap fires after the threshold. Keep the replacement
	// echoing so it is not declared dead too.
	for range legPongMissThresholdDefault + 3 {
		mu.Lock()
		r := replID
		mu.Unlock()
		if r != (uuid.UUID{}) {
			rg.legLivenessMu.Lock()
			rg.legPongSeen[r] = true
			rg.legLivenessMu.Unlock()
		}
		rg.legLivenessServiceFn(legLivenessIntervalDefault)
	}

	require.Eventually(t, func() bool {
		rg.mu.Lock()
		defer rg.mu.Unlock()
		return len(rg.legs) == 1 && rg.legs[0].tp.Entry.ID != deadID
	}, 2*time.Second, 20*time.Millisecond,
		"the sole black-holing leg must be swapped for a live replacement, never left at zero throughput")

	mu.Lock()
	defer mu.Unlock()
	require.GreaterOrEqual(t, addCalls, 1, "a replacement dial must have been attempted")
	require.Equal(t, []string{mid.String()}, gotExcl, "the replacement must exclude the dead leg's intermediate")
}

// TestLegLivenessSoleLegKeepsAliveWhenEchoing checks an echoing lone leg is never swapped
// and no replacement is dialed.
func TestLegLivenessSoleLegKeepsAliveWhenEchoing(t *testing.T) {
	rg, mts, _ := createMuxRouteGroup(t, 1)
	keep := mts[0].Entry.ID

	var addCalls int
	rg.selfHealAdd = func(_ []string) { addCalls++ }

	for range legPongMissThresholdDefault + 3 {
		rg.legLivenessMu.Lock()
		rg.legPongSeen[keep] = true
		rg.legLivenessMu.Unlock()
		rg.legLivenessServiceFn(legLivenessIntervalDefault)
	}

	rg.mu.Lock()
	defer rg.mu.Unlock()
	require.Equal(t, 1, len(rg.legs))
	require.Equal(t, keep, rg.legs[0].tp.Entry.ID, "a healthy lone leg must never be swapped")
	require.Equal(t, 0, addCalls, "no replacement dial for a healthy lone leg")
}
