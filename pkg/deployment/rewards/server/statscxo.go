// Package rewardsserver pkg/deployment/rewards/server/statscxo.go c3-app-rewards
//
// CXO first for the statistics pages, HTTP over dmsg second (#4538). It uses the server's
// own dmsg client, never a new identity, and every figure names its source.
package rewardsserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxosub"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	tpdapi "github.com/skycoin/skywire/pkg/deployment/tpd/api"
	tpdstore "github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcurl"
	"github.com/skycoin/skywire/pkg/logging"
)

// statsCXO holds the subscription manager, set once by serveStandalone. It is nil when
// embedded or in tests, and then every reader misses and HTTP is used.
var statsCXO struct {
	sync.RWMutex
	mgr *cxosub.Manager
	// newMgr builds another manager over the same client and feeds, for a
	// feed read once and then dropped whole by Close.
	newMgr func() *cxosub.Manager
}

// setStatsCXOSubMgrFromDmsg builds the CXO subscriber on the server's own dmsgC.
// It does nothing if dmsgC is nil.
func setStatsCXOSubMgrFromDmsg(dmsgC *dmsg.Client) {
	if dmsgC == nil {
		return
	}
	tpd := statsCXOPeer(deployment.Prod.TransportDiscovery)
	if (tpd == cipher.PubKey{}) {
		tpd = statsCXOPeer(deployment.Prod.TransportDiscoveryDmsg)
	}

	feedSpec := func(f cxosub.Feed) (cipher.PubKey, uint16, string, error) {
		port, prefix, ok := cxosub.FeedRoute(f)
		if !ok {
			return cipher.PubKey{}, 0, "", fmt.Errorf("unknown feed %d", f)
		}
		switch f {
		case cxosub.FeedTPDStats, cxosub.FeedTPDMetrics, cxosub.FeedTPDUptime, cxosub.FeedTPDVisorBW:
			if (tpd == cipher.PubKey{}) {
				return cipher.PubKey{}, 0, "", fmt.Errorf("no TPD publisher PK (dmsg service URL unset)")
			}
			return tpd, port, prefix, nil
		}
		// The statistics pages read no other feed; refusing here keeps a
		// stray AcquireFor from opening a subscription nothing consumes.
		return cipher.PubKey{}, 0, "", fmt.Errorf("feed %d not used by the statistics pages", f)
	}

	newMgr := func() *cxosub.Manager {
		return cxosub.NewManager(cxosub.Deps{
			Dmsg:     func() *dmsg.Client { return dmsgC },
			FeedSpec: feedSpec,
			Log:      logging.MustGetLogger("reward-stats-cxosub"),
		}, 0) // 0 → default cycle interval
	}
	mgr := newMgr()

	// Pin the small feeds so later page loads skip a cold sync. The metrics feed is hundreds
	// of MB and is not pinned, and pages read a digest (metricsdigest.go).
	mgr.Pin(cxosub.FeedTPDStats)
	// Pin the uptime feed too, which both uptime panels read.
	mgr.Pin(cxosub.FeedTPDUptime)

	statsCXO.Lock()
	statsCXO.mgr = mgr
	statsCXO.newMgr = newMgr
	statsCXO.Unlock()
}

// closeStatsCXO closes the manager, when the server that set it stops.
func closeStatsCXO() {
	statsCXO.Lock()
	mgr := statsCXO.mgr
	statsCXO.mgr = nil
	statsCXO.newMgr = nil
	statsCXO.Unlock()
	if mgr != nil {
		mgr.Close()
	}
}

// statsCXOMgr returns the manager, or nil when CXO is not wired.
func statsCXOMgr() *cxosub.Manager {
	statsCXO.RLock()
	defer statsCXO.RUnlock()
	return statsCXO.mgr
}

// statsCXOPeer extracts the publisher PK from a dmsg://<pk>:<port>
// service URL, or the zero PubKey when raw is empty or not a dmsg URL.
func statsCXOPeer(raw string) cipher.PubKey {
	if raw == "" {
		return cipher.PubKey{}
	}
	var u dmsgcurl.URL
	if err := u.Fill(raw); err != nil || u.Scheme != "dmsg" {
		return cipher.PubKey{}
	}
	return u.Addr.PK
}

// statsSource names where a figure came from, since a CXO snapshot may be minutes old.
type statsSource struct {
	// Via is "CXO" or "HTTP over dmsg".
	Via string
	// Path is the CXO leaf or the HTTP endpoint the figure came from.
	Path string
	// At is when the CXO snapshot's root landed. Zero for HTTP, whose
	// answer is as of the request.
	At time.Time
	// Note carries the feed's own completeness caveat, or the CXO miss
	// that sent the page to HTTP. Never empty when it applies.
	Note string
}

// String renders the source as one line for a panel footer.
func (s statsSource) String() string {
	if s.Via == "" {
		return ""
	}
	out := "source: " + s.Via
	if s.Path != "" {
		out += " " + s.Path
	}
	if !s.At.IsZero() {
		out += fmt.Sprintf(" — snapshot %s old", statsAgeString(time.Since(s.At)))
	}
	if s.Note != "" {
		out += " — " + s.Note
	}
	return out
}

// statsAgeString formats a snapshot age, keeping seconds for sub-minute ages.
func statsAgeString(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%.1fh", d.Hours())
	}
}

// cachedSourceLabel marks a figure replayed from disk cache, so the stored source does
// not read as current. An old cache with no source gets the age only.
func cachedSourceLabel(age, stored string) string {
	if stored == "" {
		return "page cache, " + age + " old"
	}
	return "page cache, " + age + " old — " + stored
}

// httpStatsSource labels a figure that came from HTTP because CXO had
// nothing, carrying the reason so the page can say why.
func httpStatsSource(endpoint, whyCXOMissed string) statsSource {
	s := statsSource{Via: "HTTP over dmsg", Path: endpoint}
	if whyCXOMissed != "" {
		s.Note = "CXO miss: " + whyCXOMissed
	}
	return s
}

// completenessNote returns the caveat for an incomplete sample, which is still shown.
func completenessNote(complete bool, confidence string) string {
	if complete {
		return ""
	}
	if confidence == "" {
		confidence = "unknown"
	}
	return "INCOMPLETE sample (" + confidence + "): treat counts as a lower bound"
}

// statsCXOLeaf reads a tpd-stats leaf, waiting out the first sync while holding the ref.
// Releasing early closes the subscriber mid-fill (#4525).
func statsCXOLeaf(path string) ([]byte, time.Time, error) {
	return statsCXOFeedLeaf(cxosub.FeedTPDStats, cxosub.TabNetworkStats, path)
}

// statsCXOFeedLeaf is statsCXOLeaf for any feed and tab.
func statsCXOFeedLeaf(feed cxosub.Feed, tab cxosub.Tab, path string) ([]byte, time.Time, error) {
	mgr := statsCXOMgr()
	if mgr == nil {
		return nil, time.Time{}, fmt.Errorf("CXO not wired")
	}
	mgr.AcquireFor(tab)
	defer mgr.ReleaseFor(tab)

	if body, ts, ok := statsCXOGet(mgr, feed, path); ok {
		return body, ts, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), cxosub.FeedFirstSyncTimeout(feed))
	defer cancel()
	if !mgr.WaitForFirstSync(ctx, feed, cxosub.FeedFirstSyncTimeout(feed)) {
		return nil, time.Time{}, fmt.Errorf("feed not synced")
	}
	if body, ts, ok := statsCXOGet(mgr, feed, path); ok {
		return body, ts, nil
	}
	return nil, time.Time{}, fmt.Errorf("no %s leaf on the feed", path)
}

// statsCXOGet reads and gunzips one leaf. Raw bodies from older publishers pass through.
func statsCXOGet(mgr *cxosub.Manager, feed cxosub.Feed, path string) ([]byte, time.Time, bool) {
	body, ts, ok := mgr.Get(feed, path)
	if !ok || len(body) == 0 {
		return nil, time.Time{}, false
	}
	decoded := cxoutils.Gunzip(body)
	if len(decoded) == 0 {
		return nil, time.Time{}, false
	}
	// Get lends the snapshot's bytes and Gunzip of a raw body returns
	// that same slice, so copy before handing it on.
	return append([]byte(nil), decoded...), ts, true
}

// cxoNetworkStats reads stats/network, the /all-transports/stats numbers. It validates by
// parsing, not size, since dmsg reads can be truncated.
func cxoNetworkStats() (*tpdapi.NetworkStats, statsSource, error) {
	body, ts, err := statsCXOLeaf(tpdapi.StatsPathNetwork)
	if err != nil {
		return nil, statsSource{}, err
	}
	var out tpdapi.NetworkStats
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, statsSource{}, fmt.Errorf("parse failed: %w", err)
	}
	return &out, statsSource{
		Via: "CXO", Path: tpdapi.StatsPathNetwork, At: ts,
		Note: completenessNote(out.Complete, out.Confidence),
	}, nil
}

// cxoVersionStats reads stats/versions — the GET /version histogram.
func cxoVersionStats() (*tpdapi.VersionStats, statsSource, error) {
	body, ts, err := statsCXOLeaf(tpdapi.StatsPathVersions)
	if err != nil {
		return nil, statsSource{}, err
	}
	var out tpdapi.VersionStats
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, statsSource{}, fmt.Errorf("parse failed: %w", err)
	}
	if len(out.Versions) == 0 {
		return nil, statsSource{}, fmt.Errorf("version histogram carried no builds")
	}
	return &out, statsSource{
		Via: "CXO", Path: tpdapi.StatsPathVersions, At: ts,
		Note: completenessNote(out.Complete, out.Confidence),
	}, nil
}

// cxoDailyStats reads stats/daily, the GET /metric daily aggregate.
func cxoDailyStats() (*tpdapi.DailyStats, statsSource, error) {
	body, ts, err := statsCXOLeaf(tpdapi.StatsPathDaily)
	if err != nil {
		return nil, statsSource{}, err
	}
	var out tpdapi.DailyStats
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, statsSource{}, fmt.Errorf("parse failed: %w", err)
	}
	if len(out.Daily) == 0 {
		return nil, statsSource{}, fmt.Errorf("daily aggregate carried no days")
	}
	return &out, statsSource{
		Via: "CXO", Path: tpdapi.StatsPathDaily, At: ts,
		Note: completenessNote(out.Complete, out.Confidence),
	}, nil
}

// cxoTransportMetrics joins the newest days leaves into the /metrics shape, newest first
// so the current day's Live and Latency win.
func cxoTransportMetrics(days int) ([]tpdstore.TransportMetric, statsSource, error) {
	if days < 1 {
		days = 1
	}
	var recs []tpdstore.TransportMetric
	var newest time.Time
	err := withMetricsFeed(days, cxosub.FeedFirstSyncTimeout(cxosub.FeedTPDMetrics), func(mgr *cxosub.Manager) (err error) {
		recs, newest, err = readCXOTransportMetrics(mgr, days)
		return err
	})
	if err != nil {
		return nil, statsSource{}, err
	}
	return recs, statsSource{Via: "CXO", Path: tpdstore.MetricsDayPrefix + "*", At: newest}, nil
}

// metricsFeedMu lets one fill of the metrics feed run at a time, so a page
// read during a digest build does not hold the feed a second time.
var metricsFeedMu sync.Mutex

// withMetricsFeed fills the metrics feed on its own manager, runs fn and closes it, so
// the snapshot is not kept referenced.
func withMetricsFeed(days int, wait time.Duration, fn func(*cxosub.Manager) error) error {
	statsCXO.RLock()
	newMgr := statsCXO.newMgr
	statsCXO.RUnlock()
	if newMgr == nil {
		return fmt.Errorf("CXO not wired")
	}
	if !metricsFeedMu.TryLock() {
		return fmt.Errorf("the metrics feed is being read")
	}
	defer metricsFeedMu.Unlock()
	mgr := newMgr()
	defer mgr.Close()
	mgr.AcquireMetricsFor(cxosub.TabTransportMetrics, days)
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if !mgr.WaitForFirstSync(ctx, cxosub.FeedTPDMetrics, wait) {
		return fmt.Errorf("metrics feed not synced within %s", wait)
	}
	return fn(mgr)
}

// readCXOTransportMetrics assembles a synced snapshot. Large days arrive as
// "<day>/part/<NNNN>" leaves, and a day with a bad part is left out.
func readCXOTransportMetrics(mgr *cxosub.Manager, days int) ([]tpdstore.TransportMetric, time.Time, error) {
	byDate, dates, newest, err := metricsDayBodies(mgr)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(dates) > days {
		dates = dates[:days]
	}
	perDay := make([][]tpdstore.TransportMetric, 0, len(dates))
	for _, date := range dates {
		if recs, ok := decodeMetricsDay(byDate[date]); ok {
			perDay = append(perDay, recs)
		}
	}
	if len(perDay) == 0 {
		return nil, time.Time{}, fmt.Errorf("no metrics day leaf parsed")
	}
	return tpdstore.MergeDailyMetrics(perDay), newest, nil
}
