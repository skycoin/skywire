// Package store pkg/deployment/tpd/store/uptime_errors_test.go c3-net-discovery
package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// A store that does not answer gives an error, not visors without days.
func TestUptimesOfAStoreThatFails(t *testing.T) {
	s := newTestRedisStore(t)
	ctx := context.Background()
	pk, _ := cipher.GenerateKeyPair()
	require.NoError(t, s.RecordHeartbeat(ctx, pk, "v1"))
	sums, err := s.GetAllVisorSummaries(ctx, true, true)
	require.NoError(t, err)
	require.Len(t, sums, 1)
	require.Len(t, sums[0].Daily, 1)
	require.Len(t, sums[0].Timeline, 1)

	key := uptimeTimelineKey(pk.Hex(), time.Now().UTC().Format("2006-01-02"))
	require.NoError(t, s.client.Del(ctx, key).Err())
	require.NoError(t, s.client.HSet(ctx, key, "x", 1).Err()) // BITCOUNT fails on it
	_, err = s.GetAllVisorSummaries(ctx, true, false)
	require.Error(t, err)
}

func TestTransportUptimesInBatches(t *testing.T) {
	s := newTestRedisStore(t)
	ctx := context.Background()
	ids := make([]uuid.UUID, scanBatch+3)
	for i := range ids {
		ids[i] = uuid.New()
	}
	last := ids[len(ids)-1]
	require.NoError(t, s.RecordTransportHeartbeat(ctx, last, "stcpr", time.Time{}))
	sums, err := s.GetTransportUptimeSummaries(ctx, ids, false, false)
	require.NoError(t, err)
	require.Len(t, sums, len(ids))
	for _, sum := range sums {
		require.Equal(t, sum.ID == last, sum.Online)
	}
}

// A day already in the backup file is not written again.
func TestBandwidthBackupWritesADayOnce(t *testing.T) {
	s := newTestRedisStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	day := time.Now().UTC().AddDate(0, 0, -8)
	for range 2 { // the second run finds the key an unfinished first one left
		require.NoError(t, s.client.SAdd(ctx, s.visorAllKey(), "ab").Err())
		require.NoError(t, s.client.HSet(ctx, s.visorBandwidthDailyKey("ab", day), "bandwidth", 5).Err())
		require.NoError(t, s.BackupAndCleanOldBandwidth(ctx, dir))
	}
	got, err := os.ReadFile(filepath.Join(dir, "ab.txt")) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, day.Format("2006-01-02")+" 5\n", string(got))
}

func TestVisorBWDayKept(t *testing.T) {
	s := newTestRedisStore(t)
	require.NoError(t, s.SaveVisorBWDay("2026-12-01", []byte("x")))
	require.Empty(t, s.LoadVisorBWDay("2026-12-01"), "no archive")
	s.SetLeafArchive(t.TempDir())
	require.Empty(t, s.LoadVisorBWDay("2026-12-01"))
	require.NoError(t, s.SaveVisorBWDay("2026-12-01", []byte("x")))
	require.Equal(t, "x", string(s.LoadVisorBWDay("2026-12-01")))
}
