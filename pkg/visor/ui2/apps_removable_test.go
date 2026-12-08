package ui2

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAppRemovable offers removal only for entries the operator added: the
// apps the visor ships keep their entry.
func TestAppRemovable(t *testing.T) {
	for _, name := range []string{"pty", "skydns", "skymail", "skynet", "vpn-router", "skychat", "vpn-client", "resolver-dmsg"} {
		require.False(t, AppRemovable(name), name)
	}
	for _, name := range []string{"skynet-client-1022", "skysocks-client-2", "my-own-app"} {
		require.True(t, AppRemovable(name), name)
	}
}
