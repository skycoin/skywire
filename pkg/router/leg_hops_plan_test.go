// Package router pkg/router/leg_hops_plan_test.go c2-net-routing
package router

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// threeHopRoute is local -> a -> b -> exit over fresh transports.
func threeHopRoute(local, exit cipher.PubKey) []routing.Hop {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	return []routing.Hop{
		{TpID: uuid.New(), From: local, To: a},
		{TpID: uuid.New(), From: a, To: b},
		{TpID: uuid.New(), From: b, To: exit},
	}
}

// TestLegForwardMinHopsRaisesToGroupLength checks that an added leg of a 3-hop
// group is planned at 3 hops even when the visor floor is 2, and that a floor
// already at or above the group's length is left alone.
func TestLegForwardMinHopsRaisesToGroupLength(t *testing.T) {
	r := newPoolTestRouter(t)
	exit, _ := cipher.GenerateKeyPair()
	local, _ := cipher.GenerateKeyPair()
	rg, _ := poolTunnel(t, r, exit, local, 49194, tunnelRoleActive, threeHopRoute(local, exit), 40, 0)

	require.Equal(t, 3, rg.legForwardMinHops(0, 0, 2), "visor floor 2, legs of 3")
	require.Equal(t, 3, rg.legForwardMinHops(0, 2, 1), "dial floor 2, legs of 3")
	require.Equal(t, 0, rg.legForwardMinHops(0, 3, 1), "dial floor already 3")
	require.Equal(t, 4, rg.legForwardMinHops(4, 0, 2), "forward floor above the legs stays")
}

// TestWarmPlanOfGroupLengthSkipsOtherLengths checks that the rotation add-leg
// is served the pooled plan of its group's length, not the first plan cached.
func TestWarmPlanOfGroupLengthSkipsOtherLengths(t *testing.T) {
	r := newPoolTestRouter(t)
	exit, _ := cipher.GenerateKeyPair()
	local, _ := cipher.GenerateKeyPair()
	rg, _ := poolTunnel(t, r, exit, local, 49195, tunnelRoleActive, threeHopRoute(local, exit), 40, 0)

	mid, _ := cipher.GenerateKeyPair()
	short := poolRoute(local, mid, exit, uuid.New(), uuid.New())
	long := threeHopRoute(local, exit)
	r.warmRoutes.put(exit, 2, short, reverseHops(short))
	r.warmRoutes.put(exit, 2, long, reverseHops(long))

	fwd, _, _, ok := r.warmPlanOfGroupLength(rg, exit, 2, nil, nil, nil)
	require.True(t, ok)
	require.Len(t, fwd, 3)
	require.Equal(t, long[0].TpID, fwd[0].TpID)
}
