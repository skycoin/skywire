// Package api pkg/deployment/tpd/api/limits_test.go c3-net-discovery
package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
)

func TestBandwidthDaysAsked(t *testing.T) {
	for q, want := range map[string]int{"": 7, "?limit=0": 7, "?limit=x": 7, "?limit=30": 30, "?limit=9000000000000000000": bandwidthDaysMax} {
		require.Equal(t, want, bandwidthDaysAsked(httptest.NewRequest(http.MethodGet, "/bandwidth/visor/x"+q, nil)), q)
	}
}

func TestListUnique(t *testing.T) {
	require.Equal(t, []string{"a", "b"}, listUnique([]string{"a", " a", "", "b", "a"}))
}

// A caller over dmsg is limited by its key, whatever address it claims, and one over
// plain HTTP by its address, whatever port it uses.
func TestRateLimitKeys(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	for _, next := range []func(i int, r *http.Request){
		func(i int, r *http.Request) {
			r.RemoteAddr = pk.Hex() + ":49152"
			r.Header.Set("X-Real-IP", fmt.Sprintf("192.0.2.%d", i+1))
		},
		func(i int, r *http.Request) { r.RemoteAddr = fmt.Sprintf("192.0.2.7:%d", 40001+i) },
	} {
		h := httputil.RealIP(NewPubKeyRateLimiter(1, 2).Middleware()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
		var codes []int
		for i := range 3 {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			next(i, r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			codes = append(codes, w.Code)
		}
		require.Equal(t, []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests}, codes)
	}
}

// One edge whose read hangs does not hold up another.
func TestEdgeCacheLocksOneEdge(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	c := newEdgeRespCache(time.Minute)
	reading, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		c.body(a, func() ([]byte, error) { close(reading); <-release; return []byte("[]"), nil }) //nolint:errcheck,gosec
	}()
	<-reading
	_, _, err := c.body(b, func() ([]byte, error) { return []byte("[]"), nil })
	require.NoError(t, err)
	close(release)
	<-done
	require.Empty(t, c.computing)
}

// A day whose last reading was before midnight is read again before it is saved.
func TestMetricsDayIsReadAgainAfterItCloses(t *testing.T) {
	now := time.Date(2026, 12, 20, 23, 55, 0, 0, time.UTC)
	const day = "2026-12-20"
	row := func(sent uint64) []store.TransportMetric {
		return []store.TransportMetric{{ID: "x", Type: "stcpr", Daily: []store.DailyEdgeBandwidth{{Date: day, A: &store.EdgeBandwidth{Sent: sent}}}}}
	}
	fake := &windowFake{saved: map[string][][]byte{}, metrics: row(100)}
	_, sk := cipher.GenerateKeyPair()
	pub, err := treestore.NewWithTCP("127.0.0.1:0", sk, treestore.PubConfig{InMemoryDB: true, BatchWindow: 5 * time.Millisecond})
	require.NoError(t, err)
	defer pub.Close() //nolint:errcheck
	m := &MetricsCXOPublisher{api: &API{store: fake}, pub: pub, log: logging.MustGetLogger("t"),
		parts: map[string]int{}, unsaved: map[string][][]byte{}, final: map[string]bool{}, now: func() time.Time { return now }}
	m.publish(context.Background(), false)
	require.Empty(t, fake.saved)

	now = now.Add(30 * time.Minute)
	fake.metrics = row(250)
	m.publish(context.Background(), false)
	recs, err := decodeMetricsParts(fake.saved[day])
	require.NoError(t, err)
	require.Len(t, recs, 1)
	require.EqualValues(t, 250, recs[0].Daily[0].A.Sent)
	require.NotContains(t, m.unsaved, day)
	require.Empty(t, m.final)
}
