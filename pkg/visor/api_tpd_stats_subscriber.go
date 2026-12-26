// Package visor pkg/visor/api_tpd_stats_subscriber.go c3-vis-core
// Reads TPD's stats/network, stats/versions and stats/daily leaves. Completeness stamps pass
// through for the consumer to judge (#4513).
package visor

import (
	"context"
	"errors"
	"time"

	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	tpdapi "github.com/skycoin/skywire/pkg/deployment/tpd/api"
)

// ErrTPDStatsNotReady is a cache miss, so callers fall through to HTTP.
var ErrTPDStatsNotReady = errors.New("tpd stats: cxo cache miss")

// StatsKindNetwork, StatsKindVersions and StatsKindDaily are the RPC and CLI path names.
const (
	StatsKindNetwork  = "network"
	StatsKindVersions = "versions"
	// StatsKindDaily is the GET /metric daily aggregate, newest day first.
	StatsKindDaily = "daily"
)

// statsPathForKind maps a short kind to the TreeStore path, ok false for unknown kinds.
func statsPathForKind(kind string) (string, bool) {
	switch kind {
	case StatsKindNetwork:
		return tpdapi.StatsPathNetwork, true
	case StatsKindVersions:
		return tpdapi.StatsPathVersions, true
	case StatsKindDaily:
		return tpdapi.StatsPathDaily, true
	}
	return "", false
}

// FetchTPDStatsCXO returns one aggregate's JSON. It is republished every ~12s, so an old
// lastRootAt means the subscription went quiet.
func (v *Visor) FetchTPDStatsCXO(kind string) ([]byte, time.Time, error) {
	path, ok := statsPathForKind(kind)
	if !ok {
		return nil, time.Time{}, ErrTPDStatsNotReady
	}
	mgr := v.CXOSubMgr()
	if mgr == nil {
		return nil, time.Time{}, ErrTPDStatsNotReady
	}
	mgr.AcquireFor(TabNetworkStats)
	defer mgr.ReleaseFor(TabNetworkStats)

	// Check freshness, since the cycle stops between calls and a cached leaf ages.
	maxAge := statsMaxAge(kind)
	if body, ts, ok := readStatsLeaf(mgr, path); ok && time.Since(ts) <= maxAge {
		return body, ts, nil
	}
	// Block briefly for the sync so this call need not fall back to dmsg-http.
	ctx, cancel := context.WithTimeout(context.Background(), feedFirstSyncTimeout(FeedTPDStats))
	_, _ = mgr.RefreshNow(ctx, FeedTPDStats) //nolint:errcheck
	cancel()
	if body, ts, ok := readStatsLeaf(mgr, path); ok && time.Since(ts) <= maxAge {
		return body, ts, nil
	}
	// Report a miss if still stale, since a quietly wrong aggregate is worse than a slow one.
	return nil, time.Time{}, ErrTPDStatsNotReady
}

// statsSnapshot is what readStatsLeaf needs from the CXO manager, so tests can use a map.
type statsSnapshot interface {
	Get(feed CXOFeed, path string) ([]byte, time.Time, bool)
}

// readStatsLeaf returns one leaf decompressed, or as is if it was not gzipped.
func readStatsLeaf(mgr statsSnapshot, path string) ([]byte, time.Time, bool) {
	body, ts, ok := mgr.Get(FeedTPDStats, path)
	if !ok || len(body) == 0 {
		return nil, time.Time{}, false
	}
	decoded := cxoutils.Gunzip(body)
	if len(decoded) == 0 {
		return nil, time.Time{}, false
	}
	// Walk/Get lend the snapshot's bytes and Gunzip of a raw body returns
	// that same slice, so copy before handing it to an RPC marshaller.
	return append([]byte(nil), decoded...), ts, true
}

// statsMaxAge is when a cached leaf is stale, a few publish periods (12s, or 5m for daily),
// since the cycle stops between calls.
func statsMaxAge(kind string) time.Duration {
	if kind == StatsKindDaily {
		return 15 * time.Minute
	}
	return 90 * time.Second
}
