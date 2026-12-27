// Package skysocksc cmd/skywire-cli/commands/proxy/tunnels_default_test.go c4-vis-cli
package skysocksc

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/skyenv"
)

// TestStartTunnelsDefaultIsTwo pins the default of 2, from skyenv.SkysocksClientTunnels, so
// the CLI, app and hypervisor UI defaults cannot drift apart.
func TestStartTunnelsDefaultIsTwo(t *testing.T) {
	require.Equal(t, 2, skyenv.SkysocksClientTunnels)

	f := startCmd.Flags().Lookup("tunnels")
	require.NotNil(t, f, "proxy start must still carry --tunnels")
	require.Equal(t, "2", f.DefValue)
	require.Contains(t, f.Usage, "BEST-RANKED unused route",
		"the help must say where the second tunnel is dialed")
}

// TestEffectiveTunnels checks single-group flags narrow the default to 1, and an explicit
// --tunnels >1 is left for the caller to reject.
func TestEffectiveTunnels(t *testing.T) {
	// Plain start: the default aggregation width survives.
	require.Equal(t, 2, effectiveTunnels(2, false, false, ""))
	// Explicit single tunnel = the AppDirect shortcut, exactly as before.
	require.Equal(t, 1, effectiveTunnels(1, true, false, ""))
	// --direct / --route with no --tunnels narrow to one route group.
	require.Equal(t, 1, effectiveTunnels(2, false, true, ""))
	require.Equal(t, 1, effectiveTunnels(2, false, false, "routes.json"))
	// Explicit --tunnels 2 with them is left alone, so the caller still errors.
	require.Equal(t, 2, effectiveTunnels(2, true, true, ""))
	require.Equal(t, 3, effectiveTunnels(3, true, false, "routes.json"))
}
