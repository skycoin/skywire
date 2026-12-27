// Package clirewards cmd/skywire-cli/commands/rewards/cycle_missed_test.go c4-vis-cli
package clirewards

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMissedDays(t *testing.T) {
	dir := t.TempDir()
	touch := func(name string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600))
	}
	now := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)
	d := newDayCycle(nil, cycleConfig{})
	d.now = func() time.Time { return now }
	o := rewardOpts{date: "2026-12-19", histDir: dir}

	touch("2026-12-17_rewardtxn0.csv")
	require.Empty(t, d.missedDays(o), "a new work dir")
	touch("2026-12-10_rewardtxn0.csv")
	touch("2026-12-15.txt")
	touch("2026-12-16.txt.pending")
	require.Equal(t, []string{"2026-12-14", "2026-12-18"}, d.missedDays(o))
	require.Empty(t, d.missedDays(o), "tried just now")
	now = now.Add(time.Hour)
	require.Len(t, d.missedDays(o), 2)
}

func TestUptimesComplete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "2026-12-19_ut.txt")
	require.Error(t, uptimesComplete(path, "2026-12-19", 0))
	require.NoError(t, uptimesComplete(path, "2026-12-19", 3))
	require.NoError(t, os.WriteFile(path, []byte("a\nb\nc\nd\ne\nf\n"), 0o600))
	require.Error(t, uptimesComplete(path, "2026-12-19", 2))
	require.NoError(t, uptimesComplete(path, "2026-12-19", 5))
}

func TestEqualRewardsKeepOneOrder(t *testing.T) {
	nodes := []nodeinfo{{SkyAddr: "c", Reward: 1}, {SkyAddr: "a", Reward: 1}, {SkyAddr: "b", Reward: 1}, {SkyAddr: "d", Reward: 2}}
	for range 20 {
		got := sumRewardsByAddress(nodes)
		require.Equal(t, []string{"d", "a", "b", "c"}, []string{got[0].SkyAddr, got[1].SkyAddr, got[2].SkyAddr, got[3].SkyAddr})
	}
}
