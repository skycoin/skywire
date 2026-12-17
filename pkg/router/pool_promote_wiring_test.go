// Package router pkg/router/pool_promote_wiring_test.go c2-net-routing
package router

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// TestPromoteWiringRunsOnceOnPromotion checks that a tunnel dialed as a pooled
// standby gets its policy wiring when the shape promotes it, and only once.
func TestPromoteWiringRunsOnceOnPromotion(t *testing.T) {
	r := newPoolTestRouter(t)
	exit, _ := cipher.GenerateKeyPair()
	local, _ := cipher.GenerateKeyPair()
	sb, _ := poolTunnel(t, r, exit, local, 49192, tunnelRoleStandby,
		[]routing.Hop{{TpID: uuid.New(), From: local, To: exit}}, 40, 0)
	sb.SetTunnelRole(tunnelRoleStandby)

	wired := 0
	sb.setPromoteWiring(func() { wired++ })
	require.Zero(t, wired, "a standby is not wired")

	sb.SetTunnelRole(tunnelRoleActive)
	require.Equal(t, 1, wired, "promotion wires the tunnel")

	sb.SetTunnelRole(tunnelRoleStandby)
	sb.SetTunnelRole(tunnelRoleActive)
	require.Equal(t, 1, wired, "a second promotion keeps the first wiring")

	act, _ := poolTunnel(t, r, exit, local, 49193, tunnelRoleActive,
		[]routing.Hop{{TpID: uuid.New(), From: local, To: exit}}, 40, 0)
	act.SetTunnelRole(tunnelRoleActive)
	act.setPromoteWiring(func() { wired++ })
	require.Equal(t, 2, wired, "a tunnel already active is wired at once")
}
