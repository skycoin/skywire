//go:build !js

package appcommon

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A query in UTC finds the lines a visor in another zone wrote. The keys are
// the local time text of each line, so the query is compared in that zone.
func TestLogsSinceQueryInOtherZone(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("CST", -6*60*60)
	t.Cleanup(func() { time.Local = old })

	store, err := NewBBoltLogStore(filepath.Join(t.TempDir(), "agent_log.db"), "agent")
	require.NoError(t, err)
	written := time.Date(2026, 12, 4, 19, 38, 58, 0, time.Local)
	_, err = store.Write([]byte("[" + written.Format(timeLayout) + "] INFO [proc:agent]: I am cx-agent\n"))
	require.NoError(t, err)

	lines, err := store.LogsSince(written.Add(-time.Minute).UTC())
	require.NoError(t, err)
	require.Len(t, lines, 1)
	require.Contains(t, lines[0], "I am cx-agent")

	lines, err = store.LogsSince(written.Add(time.Minute).UTC())
	require.NoError(t, err)
	require.Empty(t, lines)
}
