// Package api pkg/deployment/tpd/api/cxo_uptime_publisher.go c3-net-discovery
//
// CXO publisher for network-wide visor uptime in the GET /uptimes?v=v3 shape, with the
// integrated tracker's exact online and offline intervals.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// uptimePublishDays are the windows the hvui's Network Uptime tab offers. Others fall back
// to HTTP/DMSG-HTTP.
var uptimePublishDays = []int{1, 7, 30}

// uptimePublishInterval is 60s, as redis state refreshes on the ~90s heartbeat and faster
// ticks would republish identical Roots.
const uptimePublishInterval = 60 * time.Second

// UptimeCXOPublisher writes one gzipped leaf per window, uptimes/days/<n>. A leaf per visor
// never finishes filling before the delivering dmsg conn closes. Closed by Close.
type UptimeCXOPublisher struct {
	api *API
	pub *treestore.Publisher
	log *logging.Logger

	cancel context.CancelFunc
	done   chan struct{}

	mu        sync.Mutex
	lastError error
}

// compactVisorSummary is store.VisorSummary with 36-byte timeline bitmaps, to stay under
// MaxObjectSize. Keep JSON tags in sync with pkg/visor's FetchVisorUptimeCXO.
type compactVisorSummary struct {
	PK       cipher.PubKey     `json:"pk"`
	Online   bool              `json:"on"`
	Version  string            `json:"v,omitempty"`
	Daily    map[string]string `json:"d,omitempty"`
	Timeline map[string][]byte `json:"tb,omitempty"` // date -> 36-byte bitmap
}

// StartUptimeCXOPublisher starts a publisher any subscriber may read. It is best-effort, so
// log an error and continue, as HTTP /uptimes stays the source of truth.
func StartUptimeCXOPublisher(ctx context.Context, api *API, dmsgC *dmsg.Client, sk cipher.SecKey, logger logging.FieldLogger) (*UptimeCXOPublisher, error) {
	log := logging.MustGetLogger("tpd-cxo-uptime-pub")

	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: dmsgC}, sk, treestore.PubConfig{
		Logger:     log,
		InMemoryDB: true, // recomputed from redis on each tick
		DmsgPort:   skyenv.DmsgTPDUptimeCXOPort,
	})
	if err != nil {
		return nil, err
	}
	pub.SetAllowlist(nil) // open feed

	pubCtx, cancel := context.WithCancel(ctx)
	up := &UptimeCXOPublisher{
		api:    api,
		pub:    pub,
		log:    log,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	if logger != nil {
		logger.WithField("feed_pk", pub.Feed()).WithField("dmsg_port", skyenv.DmsgTPDUptimeCXOPort).
			Info("CXO uptime publisher running")
	}
	go up.loop(pubCtx)
	return up, nil
}

// FeedPK returns the publisher's feed PK (TPD's own PK). Subscribers
// connect to this PK at port skyenv.DmsgTPDUptimeCXOPort.
func (u *UptimeCXOPublisher) FeedPK() cipher.PubKey { return u.pub.Feed() }

// Close stops the ticker and tears down the publisher.
func (u *UptimeCXOPublisher) Close() error {
	if u.cancel != nil {
		u.cancel()
	}
	<-u.done
	return u.pub.Close()
}

func (u *UptimeCXOPublisher) loop(ctx context.Context) {
	defer close(u.done)

	// Publish once immediately so a freshly-connected subscriber
	// gets a snapshot without waiting a full tick.
	u.publishOnce(ctx)

	t := time.NewTicker(uptimePublishInterval)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			u.publishOnce(ctx)
		}
	}
}

func (u *UptimeCXOPublisher) publishOnce(ctx context.Context) {
	// The cache does not depend on the day window, so compute once and republish per window.
	full := u.api.getUptimesV2FromCache()
	if full == nil {
		full = []store.VisorSummary{}
	}
	now := time.Now().UTC()

	// Enrich every entry with timeline data once. Avoids redoing the
	// Redis-backed daily-timeline lookups per window.
	enriched := make([]store.VisorSummary, len(full))
	copy(enriched, full)
	for i := range enriched {
		enriched[i].Timeline = u.api.store.GetDailyTimeline(ctx, enriched[i].PK.Hex(), now)
	}

	for _, days := range uptimePublishDays {
		// Trim Daily and Timeline to the requested day window so the
		// payload doesn't carry more than the subscriber asked for.
		trimmed := trimSummariesToDays(enriched, days, now)
		u.publishWindow(days, trimmed)
	}
}

// publishWindow writes the window as one gzipped leaf, so fills complete (see the type doc).
// It is Put even when empty, so a Root always exists.
func (u *UptimeCXOPublisher) publishWindow(days int, summaries []store.VisorSummary) {
	compact := make([]compactVisorSummary, 0, len(summaries))
	for i := range summaries {
		compact = append(compact, toCompactVisorSummary(summaries[i]))
	}
	body, err := json.Marshal(compact)
	if err != nil {
		u.log.WithError(err).WithField("days", days).Warn("uptime window marshal failed")
		u.recordError(err)
		return
	}
	// gzip before Put, as CXO stores bytes verbatim. Subscribers auto-detect (cxoutils.Gunzip).
	if err := u.pub.Put(uptimePath(days), cxoutils.Gzip(body)); err != nil {
		u.log.WithError(err).WithField("days", days).Warn("uptime publisher Put failed")
		u.recordError(err)
		return
	}
}

// toCompactVisorSummary converts a store.VisorSummary to the compact shape, packing each
// day's timeline into a 36-byte bitmap.
func toCompactVisorSummary(s store.VisorSummary) compactVisorSummary {
	c := compactVisorSummary{
		PK:      s.PK,
		Online:  s.Online,
		Version: s.Version,
		Daily:   s.Daily,
	}
	if len(s.Timeline) > 0 {
		c.Timeline = make(map[string][]byte, len(s.Timeline))
		for date, line := range s.Timeline {
			c.Timeline[date] = timelineStringToBitmap(line)
		}
	}
	return c
}

// timelineStringToBitmap packs a v3 288-char '.'/' ' timeline string into the
// 36-byte MSB-first bitmap redis/pkg/visor-stats already use ('.' = bit set).
func timelineStringToBitmap(line string) []byte {
	bm := make([]byte, 36)
	for i := 0; i < len(line) && i < 288; i++ {
		if line[i] == '.' {
			bm[i/8] |= 1 << uint(7-i%8)
		}
	}
	return bm
}

func (u *UptimeCXOPublisher) recordError(err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.lastError = err
}

// LastError returns the most recent error encountered by the publish
// loop, or nil if the last tick succeeded for every window.
func (u *UptimeCXOPublisher) LastError() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.lastError
}

// UptimePath returns the TreeStore path for a day window, so visor-side subscribers need not
// duplicate the format.
func UptimePath(days int) string { return uptimePath(days) }

func uptimePath(days int) string {
	return fmt.Sprintf("uptimes/days/%d", days)
}

// trimSummariesToDays drops Daily and Timeline entries older than days UTC days before now.
// days <= 0 means no trim.
func trimSummariesToDays(in []store.VisorSummary, days int, now time.Time) []store.VisorSummary {
	if days <= 0 {
		return in
	}
	cutoff := now.AddDate(0, 0, -days).Format("2006-01-02")
	out := make([]store.VisorSummary, len(in))
	for i, s := range in {
		out[i] = s
		if len(s.Daily) > 0 {
			d := make(map[string]string, len(s.Daily))
			for k, v := range s.Daily {
				if k >= cutoff {
					d[k] = v
				}
			}
			out[i].Daily = d
		}
		if len(s.Timeline) > 0 {
			t := make(map[string]string, len(s.Timeline))
			for k, v := range s.Timeline {
				if k >= cutoff {
					t[k] = v
				}
			}
			out[i].Timeline = t
		}
	}
	return out
}

// Publisher returns the underlying feed publisher, for introspection.
func (x *UptimeCXOPublisher) Publisher() *treestore.Publisher { return x.pub }
