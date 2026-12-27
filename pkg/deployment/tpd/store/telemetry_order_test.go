// Package store pkg/deployment/tpd/store/telemetry_order_test.go c3-net-discovery
package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// A held report written after a newer one must not count the whole counter again.
func TestApplyTelemetryLeavesOutAnOlderReport(t *testing.T) {
	s := newTestRedisStore(t)
	ctx := context.Background()
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	id := transport.MakeTransportID(a, b, tptypes.STCPR)
	now := time.Now()
	for _, r := range []struct {
		sent uint64
		ago  time.Duration
	}{{1000, 3 * time.Second}, {1500, time.Second}, {1200, 2 * time.Second}, {1600, 0}} {
		require.NoError(t, s.ApplyTelemetry(ctx, []TelemetryUpdate{{ID: id, Reporter: a, Sent: r.sent, Type: "stcpr", At: now.Add(-r.ago)}}))
	}
	var total uint64
	for d := range 2 { // the test may run at midnight
		rows, err := s.GetTransportBandwidth(ctx, id, "daily", d+1)
		require.NoError(t, err)
		total = 0
		for _, row := range rows {
			total += row.Bandwidth
		}
	}
	require.EqualValues(t, 600, total)
}

func TestTransportEdges(t *testing.T) {
	s := newTestRedisStore(t)
	ctx := context.Background()
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	e := transport.MakeEntry(a, b, tptypes.DMSG, transport.LabelAutomatic)
	require.NoError(t, s.RegisterTransportsBatch(ctx, a, []*transport.SignedEntry{{Entry: &e}}))
	unknown := uuid.New()
	pairs, err := s.TransportEdges(ctx, []uuid.UUID{e.ID, unknown})
	require.NoError(t, err)
	require.Equal(t, map[uuid.UUID][2]cipher.PubKey{e.ID: e.Edges}, pairs)
}

// A touch keeps the stored edges of a long-lived transport, and its ID gives the type
// when they are gone.
func TestLongLivedTransportKeepsItsType(t *testing.T) {
	s := newTestRedisStore(t)
	ctx := context.Background()
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	e := transport.MakeEntry(a, b, tptypes.DMSG, transport.LabelAutomatic)
	require.NoError(t, s.RegisterTransportsBatch(ctx, a, []*transport.SignedEntry{{Entry: &e}}))
	key := s.bandwidthEdgesKey(e.ID.String())
	require.NoError(t, s.client.Expire(ctx, key, time.Minute).Err())
	_, err := s.TouchTransports(ctx, a, []uuid.UUID{e.ID})
	require.NoError(t, err)
	require.Greater(t, s.client.TTL(ctx, key).Val(), time.Hour)

	ix := &bwDayIndex{byID: map[uuid.UUID]uint64{e.ID: 1}, edges: map[uuid.UUID][2]cipher.PubKey{e.ID: e.Edges}, types: map[uuid.UUID]string{}}
	s.recoverBandwidthTypes(ctx, ix, time.Now())
	require.Equal(t, "dmsg", ix.types[e.ID])
}

func TestTimelineOutsideTheDaysKept(t *testing.T) {
	s := newTestRedisStore(t)
	bitmap := make([]byte, transportTimelineBitmapBytes)
	for _, days := range []int{-30, 3, 400} {
		require.Error(t, s.IngestTransportTimeline(context.Background(), uuid.New(), time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02"), bitmap))
	}
	require.NoError(t, s.IngestTransportTimeline(context.Background(), uuid.New(), time.Now().UTC().Format("2006-01-02"), bitmap))
}
