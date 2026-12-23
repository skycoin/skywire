// Package clidmsg cmd/skywire-cli/commands/dmsg/root_test.go c4-vis-cli
package clidmsg

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

// The old names under `cli dmsg` must stay equal to the ones under `cli`.
func TestOldNamesKeepFlagsAndSubcommands(t *testing.T) {
	for _, names := range [][2]*cobra.Command{{ScpCmd, scpDmsgCmd}, {CatCmd, catDmsgCmd}} {
		current, old := names[0], names[1]
		require.Equal(t, RootCmd, old.Parent())
		require.Equal(t, current.Use, old.Use)
		require.Equal(t, current.Long, old.Long)
		require.Len(t, old.Commands(), len(current.Commands()))

		require.True(t, current.HasFlags())
		current.Flags().VisitAll(func(f *pflag.Flag) {
			same := old.Flags().Lookup(f.Name)
			require.NotNil(t, same, f.Name)
			require.Equal(t, f.DefValue, same.DefValue, f.Name)
			require.Equal(t, f.Shorthand, same.Shorthand, f.Name)
		})
	}
}
