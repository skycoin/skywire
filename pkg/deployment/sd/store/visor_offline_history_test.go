package store

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// A visor offline today is still listed with yesterday's uptime and version, because the
// reward run reads yesterday after midnight.
func TestVisorSummariesKeepOfflineVisorHistory(t *testing.T) {
	ctx := context.Background()
	s := visorTestStore(t)

	pk, _ := cipher.GenerateKeyPair()
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	require.NoError(t, s.client.HSet(ctx, sdUptimeKey(pk.Hex(), yesterday), "version", "v1.3.132").Err())
	require.NoError(t, s.client.SAdd(ctx, sdUptimeOnlineKey(yesterday), pk.Hex()).Err())

	for slot := range int64(216) {
		require.NoError(t, s.client.SetBit(ctx, sdUptimeTimelineKey(pk.Hex(), yesterday), slot, 1).Err())
	}

	sums, err := s.GetAllVisorSummaries(ctx, true, false)
	require.NoError(t, err)
	var found *VisorSummary
	for i := range sums {
		if sums[i].PK == pk {
			found = &sums[i]
		}
	}
	require.NotNil(t, found, "offline visor is missing from the summaries")
	require.False(t, found.Online)
	require.Equal(t, "v1.3.132", found.Version)
	require.Equal(t, "75.00", found.Daily[yesterday])
}

// Many reports in one 5-minute slot count once.
func TestVisorUptimeCountsSlots(t *testing.T) {
	ctx := context.Background()
	s := visorTestStore(t)
	pk, _ := cipher.GenerateKeyPair()
	for range 100 {
		require.NoError(t, s.RecordHeartbeat(ctx, pk, "v1.3.143"))
	}
	now := time.Now().UTC()
	daily, err := s.getDailyUptime(ctx, pk.Hex(), now)
	require.NoError(t, err)
	pct, err := strconv.ParseFloat(daily[now.Format("2006-01-02")], 64)
	require.NoError(t, err)
	require.Less(t, pct, 1.0)
}

func visorTestStore(t *testing.T) *redisStore {
	t.Helper()
	url := os.Getenv("SKYWIRE_TEST_REDIS")
	if url == "" {
		t.Skip("SKYWIRE_TEST_REDIS unset; no redis to test against")
	}
	ctx := context.Background()
	opt, err := redis.ParseURL(url)
	require.NoError(t, err)
	client := redis.NewClient(opt)
	t.Cleanup(func() { _ = client.Close() }) //nolint:errcheck
	s, err := newRedisStore(ctx, client, logging.MustGetLogger("test"), 0)
	require.NoError(t, err)
	require.NoError(t, s.client.FlushDB(ctx).Err())
	t.Cleanup(func() { _ = s.client.FlushDB(ctx).Err() }) //nolint:errcheck
	return s
}
