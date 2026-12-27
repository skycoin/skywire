package clirewards

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The cleanup goes by the oldest day still to pay, not by today.
func TestCleanupMinVersionOfOldestUnpaidDay(t *testing.T) {
	o := rewardOpts{date: "2026-12-26", histDir: t.TempDir()}
	day := func(s string) time.Time { d, _ := time.Parse("2006-01-02", s); return d } //nolint:errcheck
	releases := `[{"tag_name":"v1.3.10","published_at":"` + day("2026-11-01").Format(time.RFC3339) + `"},{"tag_name":"v1.3.20","published_at":"` + day("2026-12-11").Format(time.RFC3339) + `"}]`
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(o.histDir, name), []byte(text), 0o600))
	}
	write(releasesFile, releases)
	write("2026-12-20_rewardtxn0.csv", "")
	require.Equal(t, "v1.3.10", cleanupMinVersion(o))
	write("2026-12-20.txt", "txid")
	require.Equal(t, "v1.3.20", cleanupMinVersion(o))
}

func TestSettledBandwidth(t *testing.T) {
	f := filepath.Join(t.TempDir(), "b.json")
	require.False(t, settledBandwidth(f))
	for text, want := range map[string]bool{
		`{"version":2,"transports":[]}`:                false,
		`{"version":3,"visors":{}}`:                    false,
		`{"version":3,"visors":{"02ab":{"stcpr":10}}}`: true,
	} {
		require.NoError(t, os.WriteFile(f, []byte(text), 0o600))
		require.Equal(t, want, settledBandwidth(f), text)
	}
}
