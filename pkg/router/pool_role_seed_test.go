// Package router pkg/router/pool_role_seed_test.go c2-net-routing
//
// The role must be on the group before the dial reads the mux width or wires SetSelfHeal.
package router

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// TestStandbySeededAtCreationNeverGetsASecondLeg checks a standby stays single-leg through
// every widening path.
func TestStandbySeededAtCreationNeverGetsASecondLeg(t *testing.T) {
	const width = 2
	const app = "skysocks-client-roleseed-test"
	r := newPoolTestRouter(t)
	exit, _ := cipher.GenerateKeyPair()
	local, _ := cipher.GenerateKeyPair()

	// What saveRouteGroupRules now does at creation: app name, then the role
	// from DialOptions.TunnelRole — before anything reads the mux width.
	standby, _ := poolTunnel(t, r, exit, local, 49250, "",
		[]routing.Hop{{TpID: uuid.New(), From: local, To: exit}}, 40, 0)
	standby.SetAppName(app)
	standby.SetTunnelRole(tunnelRoleStandby)

	// The dial's width gate: this is what keeps SetSelfHeal and the background
	// establishMuxRoutes — both behind `muxTarget > 1` — from ever running.
	require.Equal(t, 1, standby.dialMuxTarget(width),
		"a standby tunnel's dial must be clamped to one leg, so establishMuxRoutes never runs for it")
	require.False(t, standby.poolWideningAllowed())

	// The self-heal top-up and the adaptive re-cap, for the same group.
	widened := 0
	standby.SetSelfHeal(func([]string) { widened++ }, width)
	require.Equal(t, 1, standby.muxWidthTarget(), "the width offered to a standby tunnel is clamped to one leg")
	standby.setSelfHealTarget(width)
	require.Equal(t, 1, standby.muxWidthTarget(), "an adaptive re-tune must not widen a standby tunnel either")
	standby.maybeSelfHeal()
	require.Zero(t, widened, "nothing may widen a standby tunnel")

	// A group of the same app whose role has not landed yet is treated the
	// same way — the app is known to report roles, so "no role" is in flight.
	pending, _ := poolTunnel(t, r, exit, local, 49251, "",
		[]routing.Hop{{TpID: uuid.New(), From: local, To: exit}}, 40, 0)
	pending.SetAppName(app)
	require.True(t, appReportsTunnelRoles(app), "a dial that carried a role registers its app at creation")
	require.Equal(t, 1, pending.dialMuxTarget(width), "a role that has not landed yet is not a license to widen")

	// An ACTIVE tunnel of the same app keeps the visor width, at dial time and
	// afterwards: the clamp is about the role, not about the app.
	active, _ := poolTunnel(t, r, exit, local, 49252, "",
		[]routing.Hop{{TpID: uuid.New(), From: local, To: exit}}, 40, 0)
	active.SetAppName(app)
	active.SetTunnelRole(tunnelRoleActive)
	require.Equal(t, width, active.dialMuxTarget(width), "an active tunnel is dialed at the visor mux width")
	active.SetSelfHeal(func([]string) {}, width)
	require.Equal(t, width, active.muxWidthTarget(), "an active tunnel keeps its self-heal width")

	// And a dial with no role at all, from an app that never labels anything,
	// is byte-for-byte what it was.
	plain, _ := poolTunnel(t, r, exit, local, 49253, "",
		[]routing.Hop{{TpID: uuid.New(), From: local, To: exit}}, 40, 0)
	plain.SetAppName("an-app-that-never-labels-anything")
	require.Equal(t, width, plain.dialMuxTarget(width), "an app that never reports roles is unaffected")
}
