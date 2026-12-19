// Package store pkg/deployment/tpd/store/visor_offline_history_test.go c3-net-discovery
package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// A visor that was up yesterday and sent no heartbeat today is still listed
// with yesterday's uptime and version. The reward run reads yesterday after
// midnight, so a visor that went offline before then lost the day.
func TestVisorSummariesKeepOfflineVisorHistory(t *testing.T) {
	s := newTestRedisStore(t)
	ctx := context.Background()
	pk, _ := cipher.GenerateKeyPair()
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	require.NoError(t, s.client.HSet(ctx, uptimeKey(pk.Hex(), yesterday), "count", expectedVisorHeartbeatsPerDay, "version", "v1.3.132").Err())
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
