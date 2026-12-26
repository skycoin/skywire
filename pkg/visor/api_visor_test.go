package visor

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRuntimeLogsNilLogstore checks that a log RPC before the logstore is wired returns
// empty instead of panicking.
func TestRuntimeLogsNilLogstore(t *testing.T) {
	v := &Visor{} // logstore is nil

	require.NotPanics(t, func() {
		out, err := v.RuntimeLogs()
		require.NoError(t, err)
		require.Equal(t, "[]", out)
	})

	require.NotPanics(t, func() {
		delta, err := v.RuntimeLogsSince(0)
		require.NoError(t, err)
		require.Empty(t, delta.Entries)
		require.Zero(t, delta.Latest)
		require.Zero(t, delta.Dropped)
	})
}
