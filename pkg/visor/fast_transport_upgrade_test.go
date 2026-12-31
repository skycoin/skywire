// Package visor pkg/visor/fast_transport_upgrade_test.go c3-vis-core
package visor

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// An upload over sudph alone was 7 times slower than with a stcpr transport added by hand.
func TestFastTransportUpgradeable(t *testing.T) {
	require.True(t, fastTransportUpgradeable([]tptypes.Type{tptypes.SUDPH}))
	require.True(t, fastTransportUpgradeable([]tptypes.Type{tptypes.SUDPH, tptypes.WEBRTC}))
	require.False(t, fastTransportUpgradeable([]tptypes.Type{tptypes.STCPR, tptypes.SUDPH}))
	require.False(t, fastTransportUpgradeable(nil), "a peer without one gets the whole race")
}

func TestFastTransportUpgradesDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var upgrades fastTransportUpgrades
		one, _ := cipher.GenerateKeyPair()
		two, _ := cipher.GenerateKeyPair()
		require.True(t, upgrades.due(one))
		require.False(t, upgrades.due(one), "a peer that did not answer is left alone")
		require.True(t, upgrades.due(two))
		time.Sleep(fastTransportUpgradeEvery)
		require.True(t, upgrades.due(one))
		require.Len(t, upgrades.tried, 1, "old tries are forgotten")
	})
}
