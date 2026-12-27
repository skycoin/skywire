// Package cxoaggregator pkg/deployment/tpd/cxoaggregator/telemetry_foreign_test.go c3-net-discovery
package cxoaggregator

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/telemetrywire"
)

type edgesCapture struct {
	batchCapture
	pairs map[uuid.UUID][2]cipher.PubKey
}

func (c *edgesCapture) TransportEdges(context.Context, []uuid.UUID) (map[uuid.UUID][2]cipher.PubKey, error) {
	return c.pairs, nil
}

// A visor's reports count only for its own transports, and for one nobody registered yet.
func TestTelemetryOfOtherVisorsTransports(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	c, _ := cipher.GenerateKeyPair()
	own, other, unknown := uuid.UUID{15: 1}, uuid.UUID{15: 2}, uuid.UUID{15: 3}
	sink := &edgesCapture{pairs: map[uuid.UUID][2]cipher.PubKey{own: {a, b}, other: {b, c}}}
	agg := &Aggregator{sink: sink, log: logging.MustGetLogger("test")}
	blob := telemetrywire.EncodeShard(0, []telemetrywire.Entry{
		{ID: own, SentBytes: 1, Type: telemetrywire.TypeSTCPR},
		{ID: other, SentBytes: 1, Type: telemetrywire.TypeSTCPR | telemetrywire.TypeFlagSameNetwork},
		{ID: unknown, SentBytes: 1, Type: telemetrywire.TypeSTCPR},
	})
	agg.dispatchTelemetryShard(telemetrywire.LeafPath(0), blob, a)
	var got []uuid.UUID
	for _, u := range sink.updates {
		got = append(got, u.ID)
	}
	require.ElementsMatch(t, []uuid.UUID{own, unknown}, got)

	path := "transports/" + other.String() + "/" + time.Now().UTC().Format("2006-01-02") + "/timeline"
	agg.dispatchLeaf(path, make([]byte, 36), a, false)
	require.Empty(t, sink.timelines)
	agg.dispatchLeaf(path, make([]byte, 36), b, false)
	require.Len(t, sink.timelines, 1)
}

func TestSampleTime(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{{}, now.AddDate(3, 0, 0), now.Add(6 * time.Minute), now.AddDate(0, 0, -2)} {
		require.Equal(t, now, sampleTime(at, now), at)
	}
	require.Equal(t, now.Add(-time.Hour), sampleTime(now.Add(-time.Hour), now))
}

// Reports still held back are written when the discovery stops.
func TestHeldReportsAreWrittenAtTheEnd(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	sink := &batchCapture{}
	agg := &Aggregator{sink: sink, log: logging.MustGetLogger("test")}
	k := telKey{id: uuid.New(), reporter: a}
	now := time.Now()
	require.Len(t, agg.pace.offer(k, telSnap{sent: 1}, now), 1)
	require.Empty(t, agg.pace.offer(k, telSnap{sent: 7}, now.Add(time.Second)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	agg.flushPaced(ctx)
	require.Len(t, sink.updates, 1)
	require.EqualValues(t, 7, sink.updates[0].Sent)
}
