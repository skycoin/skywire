// Package router pkg/router/pool_reserve_cap_test.go c2-net-routing
package router

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/policy/preset"
	"github.com/skycoin/skywire/pkg/routing"
)

// TestSelfHealDegreeCapsPooledActiveTunnel checks that preset:adaptive's dial
// width (active plus a 512 leg reserve) does not reach an active tunnel of an
// app that keeps its own standby pool, while other apps keep the full width.
func TestSelfHealDegreeCapsPooledActiveTunnel(t *testing.T) {
	const app = "skysocks-client-reservecap-test"
	r := newPoolTestRouter(t)
	exit, _ := cipher.GenerateKeyPair()
	local, _ := cipher.GenerateKeyPair()
	adaptiveWidth := preset.AdaptRevActive() + preset.AdaptStandbyMax()

	active, _ := poolTunnel(t, r, exit, local, 49190, tunnelRoleActive,
		[]routing.Hop{{TpID: uuid.New(), From: local, To: exit}}, 40, 0)
	active.SetAppName(app)
	active.SetTunnelRole(tunnelRoleActive)
	active.SetSelfHeal(func([]string) {}, adaptiveWidth)
	require.Equal(t, preset.AdaptCap(), active.muxWidthTarget())

	active.setSelfHealTarget(adaptiveWidth)
	require.Equal(t, preset.AdaptCap(), active.muxWidthTarget(), "the per-tick retarget is capped the same way")

	active.setSelfHealTarget(2)
	require.Equal(t, 2, active.selfHealDegree(2), "a width under the cap is unchanged")

	plain, _ := poolTunnel(t, r, exit, local, 49191, "",
		[]routing.Hop{{TpID: uuid.New(), From: local, To: exit}}, 40, 0)
	plain.SetAppName("vpn-client-reservecap-test")
	plain.SetSelfHeal(func([]string) {}, adaptiveWidth)
	require.Equal(t, adaptiveWidth, plain.selfHealDegree(adaptiveWidth), "an app without a tunnel pool keeps the in-group reserve")
}
