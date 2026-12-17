package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// A visor that was up yesterday and sent no heartbeat today is still listed
// with yesterday's uptime and version. The reward run reads yesterday after
// midnight, so a visor that went offline before then lost the day.
func TestVisorSummariesKeepOfflineVisorHistory(t *testing.T) {
	url := os.Getenv("SKYWIRE_TEST_REDIS")
	if url == "" {
		t.Skip("SKYWIRE_TEST_REDIS unset; no redis to test against")
	}
	ctx := context.Background()
	st, err := newRedis(ctx, url, "", 0, 0, logging.MustGetLogger("test"))
	require.NoError(t, err)
	s := st.(*redisStore)
	require.NoError(t, s.client.FlushDB(ctx).Err())
	t.Cleanup(func() { _ = s.client.FlushDB(ctx).Err() }) //nolint:errcheck

	pk, _ := cipher.GenerateKeyPair()
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	require.NoError(t, s.client.HSet(ctx, uptimeKey(pk.Hex(), yesterday), "count", expectedHeartbeatsPerDay, "version", "v1.3.132").Err())
	require.NoError(t, s.client.SAdd(ctx, uptimeOnlineKey(yesterday), pk.Hex()).Err())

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
	require.Equal(t, "100.00", found.Daily[yesterday])
}
