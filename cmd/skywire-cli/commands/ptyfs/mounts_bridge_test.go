//go:build linux || (js && wasm)

package cliptyfs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestMountsPersistLocalUserEveryForm(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	for _, target := range []string{pk.Hex(), "skynet://" + pk.Hex(), "dmsg://" + pk.Hex()} {
		eff, rest, err := mountTransportResolve(target, false)
		require.NoError(t, err, target)
		m, err := mountsEntry(rest, "/mnt/x", "/storage", false, eff)
		require.NoError(t, err, target)
		require.Equal(t, "wl", mountsLocalUserFill(m, "wl").LocalUser, target)
		m.LocalUser = "bob"
		require.Equal(t, "bob", mountsLocalUserFill(m, "wl").LocalUser, "explicit --local-user wins: %s", target)
	}
}
