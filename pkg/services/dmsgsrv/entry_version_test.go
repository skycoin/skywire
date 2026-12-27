// Package dmsgsrv pkg/services/dmsgsrv/entry_version_test.go c3-vis-appsvc
package dmsgsrv

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/buildinfo"
)

// TestEntryVersion_MatchesTheBuild checks that standalone and visor-hosted servers advertise
// the binary's version, not the bare "0.0.1" default.
func TestEntryVersion_MatchesTheBuild(t *testing.T) {
	got := EntryVersion()
	require.Equal(t, dmsgEntryVersion(), got, "the exported form must not diverge from the internal one")

	if v := buildinfo.Get().Version; v != "" && v != "unknown" {
		require.Equal(t, v, got, "a real build must advertise its own version")
		require.NotEqual(t, "0.0.1", got)
		return
	}
	// A dev build with no stamped version deliberately reports "", which leaves
	// the entity's own default in place rather than inventing one.
	require.Empty(t, got)
}
