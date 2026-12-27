// Package commands cmd/skywire/commands/app_external_test.go c4-vis-cli
package commands

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The launcher runs a built-in app in its own process as "skywire app <name>", so each name
// must be a command that runs, not one that prints help.
func TestAppCommandsRunInOwnProcess(t *testing.T) {
	for _, name := range []string{"skysocks-srv", "skysocks-client", "skynet-srv", "skynet-client", "vpn-server", "vpn-client", "skychat"} {
		cmd, _, err := RootCmd.Find([]string{"app", name})
		require.NoError(t, err, name)
		require.Equal(t, name, cmd.Name())
		require.True(t, cmd.Runnable(), name)
	}
}
