// Package visor pkg/visor/api_tpd_uptime_subscriber.go c3-vis-core
// Reader for TPD's network-wide visor uptime CXO feed, whose subscription the
// CXOSubscriptionManager owns.
package visor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
)

// ErrTPDUptimeNotReady means no snapshot exists for the window yet. Fall back to HTTP.
var ErrTPDUptimeNotReady = errors.New("tpd uptime: cxo cache miss")

// FetchVisorUptimeCXO returns the cached uptime blob for days. Only windows the publisher
// writes (1, 7, 30) can hit.
func (v *Visor) FetchVisorUptimeCXO(days int) ([]byte, time.Time, error) {
	mgr := v.CXOSubMgr()
	if mgr == nil {
		return nil, time.Time{}, ErrTPDUptimeNotReady
	}
	mgr.AcquireFor(TabUptime)
	defer mgr.ReleaseFor(TabUptime)

	path := fmt.Sprintf("uptimes/days/%d", days)
	if body, ts, ok := readUptimeWindow(mgr, path); ok {
		return body, ts, nil
	}
	// Block briefly for the first sync so this call need not fall back to dmsg-http.
	ctx, cancel := context.WithTimeout(context.Background(), feedFirstSyncTimeout(FeedTPDUptime))
	_, _ = mgr.RefreshNow(ctx, FeedTPDUptime) //nolint:errcheck
	cancel()
	if body, ts, ok := readUptimeWindow(mgr, path); ok {
		return body, ts, nil
	}
	return nil, time.Time{}, ErrTPDUptimeNotReady
}

// uptimeCXOSubMgr is what readUptimeWindow needs from the manager, so tests need no live
// one.
type uptimeCXOSubMgr interface {
	Get(feed CXOFeed, path string) ([]byte, time.Time, bool)
	Walk(feed CXOFeed, prefix string, fn func(path string, body []byte) bool) bool
}

// compactVisorSummary mirrors the publisher's wire shape in cxo_uptime_publisher.go, so keep
// the JSON tags in sync.
type compactVisorSummary struct {
	PK       cipher.PubKey     `json:"pk"`
	Online   bool              `json:"on"`
	Version  string            `json:"v,omitempty"`
	Daily    map[string]string `json:"d,omitempty"`
	Timeline map[string][]byte `json:"tb,omitempty"` // date -> 36-byte bitmap
}

// readUptimeWindow returns v3 []store.VisorSummary JSON from one gzipped leaf, or legacy
// per-visor leaves from older TPDs. ok is false with no data.
func readUptimeWindow(mgr uptimeCXOSubMgr, path string) ([]byte, time.Time, bool) {
	if body, ts, ok := mgr.Get(FeedTPDUptime, path); ok && len(body) > 0 {
		var compact []compactVisorSummary
		if err := json.Unmarshal(cxoutils.Gunzip(body), &compact); err == nil {
			summaries := make([]store.VisorSummary, 0, len(compact))
			for i := range compact {
				summaries = append(summaries, fromCompactVisorSummary(compact[i]))
			}
			if out, ok := marshalSummaries(summaries); ok {
				return out, ts, true
			}
		}
	}
	var (
		summaries []store.VisorSummary
		firstPath string
	)
	mgr.Walk(FeedTPDUptime, path+"/", func(p string, body []byte) bool {
		var c compactVisorSummary
		if err := json.Unmarshal(body, &c); err != nil {
			return true // skip a malformed leaf; keep reassembling the rest
		}
		if firstPath == "" {
			firstPath = p
		}
		summaries = append(summaries, fromCompactVisorSummary(c))
		return true
	})
	if len(summaries) == 0 {
		return nil, time.Time{}, false
	}
	// The manager snapshot shares one lastSyncAt across the whole feed; read it
	// off any one leaf (Get on the prefix itself doesn't address a leaf).
	var newest time.Time
	if _, ts, ok := mgr.Get(FeedTPDUptime, firstPath); ok {
		newest = ts
	}
	out, ok := marshalSummaries(summaries)
	if !ok {
		return nil, time.Time{}, false
	}
	return out, newest, true
}

// marshalSummaries sorts by PK (stable output so repeated reads and cache files
// don't churn) and marshals the v3 `[]store.VisorSummary` body.
func marshalSummaries(summaries []store.VisorSummary) ([]byte, bool) {
	slices.SortFunc(summaries, func(a, b store.VisorSummary) int {
		return cmp.Compare(a.PK.Hex(), b.PK.Hex())
	})
	out, err := json.Marshal(summaries)
	if err != nil {
		return nil, false
	}
	return out, true
}

// fromCompactVisorSummary rebuilds store.VisorSummary, rendering 36-byte bitmaps back to
// timeline strings.
func fromCompactVisorSummary(c compactVisorSummary) store.VisorSummary {
	s := store.VisorSummary{
		PK:      c.PK,
		Online:  c.Online,
		Version: c.Version,
		Daily:   c.Daily,
	}
	if len(c.Timeline) > 0 {
		s.Timeline = make(map[string]string, len(c.Timeline))
		for date, bm := range c.Timeline {
			s.Timeline[date] = bitmapToTimelineString(bm)
		}
	}
	return s
}

// bitmapToTimelineString renders an MSB-first 36-byte bitmap as 288 chars, '.' set and ' '
// unset.
func bitmapToTimelineString(bm []byte) string {
	out := make([]byte, 288)
	for i := range out {
		if i/8 < len(bm) && bm[i/8]&(1<<uint(7-i%8)) != 0 {
			out[i] = '.'
		} else {
			out[i] = ' '
		}
	}
	return string(out)
}
