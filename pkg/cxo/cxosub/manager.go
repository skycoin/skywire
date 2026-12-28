// Package cxosub pkg/cxo/cxosub/manager.go c2-net-cxo
//
// On-demand CXO sync manager that keeps local snapshots of publisher feeds while a
// consumer holds them. It takes its host through Deps, so visor and services share it.
package cxosub

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// Feed identifies a publisher feed. A new one needs a const here, a case in the FeedSpec
// resolver and an entry in the tab dependencies below.
type Feed int

const (
	// FeedTPDMetrics is TPD's metrics feed, one leaf per day at metrics/day/<YYYY-MM-DD>.
	// Older publishers used metrics/days/<n>.
	FeedTPDMetrics Feed = iota
	// FeedTPDUptime is TPD's uptime-aggregate publisher
	// (uptimes/days/<n>).
	FeedTPDUptime
	// FeedSDServices is SD's services feed, one leaf per type at services/<type>/all.
	// Older publishers used services/<type>/<pk>/entry.
	FeedSDServices
	// FeedDMSGDClientsByServer is DMSG-D's feed, one leaf at clients-by-server/<server>.
	// Older publishers used clients-by-server/<server>/<client>/entry.
	FeedDMSGDClientsByServer
	// FeedTPDAllTransports is TPD's all-transports snapshot, a CXO alternative to polling
	// /all-transports for `pv -t`, `tp tree` and `tp viz`.
	FeedTPDAllTransports
	// FeedTPDStats is TPD's small aggregate stats feed (stats/network, versions, daily),
	// read by charts instead of reducing a bulk snapshot.
	FeedTPDStats
	// FeedTPDRouting is TPD's feed of live transports with latency and throughput, one leaf
	// per visor plus deltas. Visors route on it. Read it with routingfeed.Reader.
	FeedTPDRouting
	// FeedARReach is the address resolver's feed of which transport types reach each peer
	// (reach/<h>, 16 leaves). Autoconnect picks peers from it.
	FeedARReach
	// FeedTPDVisorBW is TPD's per-visor bytes sent per day, without same-IP transports.
	// The reward system pays pool 2 from it.
	FeedTPDVisorBW
	// FeedARBindings is the address resolver's peer addresses in 256 buckets, from which a
	// visor resolves stcpr, squicr and swtr.
	FeedARBindings
	// FeedTPDPerKey is TPD's per-visor transport counts by type (perkey/stats), the same as
	// the /all-transports/per-key-stats body.
	FeedTPDPerKey
)

// FeedRoute returns a feed's fixed dmsg CXO port and path prefix, shared by every
// FeedSpec. ok is false for an unknown feed.
func FeedRoute(f Feed) (port uint16, prefix string, ok bool) {
	switch f {
	case FeedTPDMetrics:
		// The prefix covers per-day and legacy per-window leaves, since a subscriber and TPD can
		// differ in version. hasPathPrefix matches whole segments.
		return skyenv.DmsgTPDMetricsCXOPort, "metrics/", true
	case FeedTPDUptime:
		return skyenv.DmsgTPDUptimeCXOPort, "uptimes/days/", true
	case FeedSDServices:
		return skyenv.DmsgSDServicesCXOPort, "services/", true
	case FeedDMSGDClientsByServer:
		return skyenv.DmsgDMSGDClientsByServerCXOPort, "clients-by-server/", true
	case FeedTPDAllTransports:
		return skyenv.DmsgTPDAllTransportsCXOPort, "transports/all/", true
	case FeedTPDStats:
		return skyenv.DmsgTPDStatsCXOPort, "stats/", true
	case FeedTPDRouting:
		return skyenv.DmsgTPDRoutingCXOPort, "routing/", true
	case FeedARReach:
		return skyenv.DmsgARReachCXOPort, "reach/", true
	case FeedTPDVisorBW:
		return skyenv.DmsgTPDVisorBWCXOPort, "visorbw/", true
	case FeedARBindings:
		return skyenv.DmsgARBindingsCXOPort, "", true
	case FeedTPDPerKey:
		return skyenv.DmsgTPDPerKeyCXOPort, "perkey/", true
	}
	return 0, "", false
}

// Tab identifies a consumer of CXO feeds, either a hypervisor UI tab or a non-UI user
// such as autoconnect or a CLI command.
type Tab int

const (
	// TabNetworkVisualizer is the network visualizer tab — needs SD
	// services + DMSG-D clients-by-server.
	TabNetworkVisualizer Tab = iota
	// TabMetrics is the metrics tab — TPD metrics + TPD uptime.
	TabMetrics
	// TabUptime is the network uptime tab — TPD uptime only.
	TabUptime
	// TabAutoconnect is the visor's public-visor autoconnect cycle —
	// SD services only (filters down to the visor type at walk time).
	TabAutoconnect
	// TabCLIServices is the service-listing CLI (`proxy list`, `vpn list`, `pv`). It shares
	// the SD services cycle with TabAutoconnect.
	TabCLIServices
	// TabCLITransports is the transport-listing CLI (`pv -t`, `tp tree`, `tp viz`).
	TabCLITransports
	// TabRoutingPolicy reads SD services so a routing policy's geo.country(pk) can resolve
	// intermediates that advertise a service.
	TabRoutingPolicy
	// TabNetworkStats reads TPD's stats feed. It has its own tab so that it does not pull in
	// the ~8 MB all-transports snapshot.
	TabNetworkStats
	// TabTransportMetrics reads only TPD's per-transport metrics. It is separate from
	// TabMetrics so it does not also hold FeedTPDUptime.
	TabTransportMetrics
	// TabARResolve is the visor's address lookup over CXO: peers' bindings
	// resolve from the resident bindings feed, HTTP on a miss.
	TabARResolve
	// TabNetworkView reads TPD's per-key feed (~38 KB of counts) and holds no other feed.
	TabNetworkView
)

// tabFeedDeps maps each tab to its feeds. A feed shared by tabs sums their refcounts.
var tabFeedDeps = map[Tab][]Feed{
	TabNetworkVisualizer: {FeedSDServices, FeedDMSGDClientsByServer},
	TabMetrics:           {FeedTPDMetrics, FeedTPDUptime},
	TabUptime:            {FeedTPDUptime},
	TabAutoconnect:       {FeedSDServices, FeedARReach},
	TabCLIServices:       {FeedSDServices},
	TabCLITransports:     {FeedTPDRouting},
	TabRoutingPolicy:     {FeedSDServices},
	TabNetworkStats:      {FeedTPDStats},
	TabTransportMetrics:  {FeedTPDMetrics},
	TabARResolve:         {FeedARBindings},
	TabNetworkView:       {FeedTPDPerKey},
}

// Deps are the host-injected dependencies that decouple the manager from any host type.
type Deps struct {
	// Dmsg returns the live dmsg client, nil early in startup or with DMSG disabled. It is
	// called on each sync.
	Dmsg func() *dmsg.Client
	// Dial, when set, is how subscribers reach publishers instead of a plain
	// dmsg dial (dmsgcxo.Network.Dialer).
	Dial func(ctx context.Context, addr dmsg.Addr) (net.Conn, error)
	// FeedSpec resolves a feed to publisher PK, port and prefix. An error means the feed
	// cannot sync until the host config is fixed.
	FeedSpec func(Feed) (peerPK cipher.PubKey, port uint16, prefix string, err error)
	// Log is the logger; nil falls back to a default package logger.
	Log *logging.Logger
}

// Manager owns the per-feed cycle goroutines + the in-memory
// snapshots they populate. Construct with NewManager.
type Manager struct {
	deps     Deps
	log      *logging.Logger
	interval time.Duration // longest retry pause (cxo_subscribe_interval)
	grace    time.Duration // delay after last release before stopping the cycle

	mu     sync.Mutex
	closed bool
	feeds  map[Feed]*managedFeed
	pinned map[Feed]bool // feeds held continuously (never grace-stopped)
}

// managedFeed holds a single feed's runtime state.
type managedFeed struct {
	// syncMu serializes syncOnce, which binds a fixed per-feed dmsg port for the whole cycle.
	// Without it a concurrent RefreshNow fails with "port already occupied".
	syncMu sync.Mutex

	// Snapshot data — populated by syncOnce, read by Get / Walk.
	snapMu     sync.RWMutex
	snapshot   map[string][]byte
	lastSyncAt time.Time
	// metricsDays is how many days of FeedTPDMetrics are fetched, 0 for one.
	// Guarded by snapMu.
	metricsDays int
	// restart asks the running session to start over, for a wider window.
	restart chan struct{}
	// filled is set once a sync came from a whole Root rather than from a
	// partial-fill salvage. WaitForFirstSync waits for it.
	filled  bool
	lastErr error // sticky last error from syncOnce; cleared on success
	// These record the cache before Close, to tell an empty publisher Root from a filter that
	// dropped everything. Shown by `cxo status`.
	lastSyncCachePaths int
	lastSyncCacheKeys  []string

	// Lifecycle (mutated only under manager.mu).
	refcount  int
	cancel    context.CancelFunc // stops the cycle goroutine
	done      chan struct{}      // closed when the cycle goroutine exits
	stopTimer *time.Timer        // pending grace-expiry stop
}

func newManagedFeed() *managedFeed {
	return &managedFeed{restart: make(chan struct{}, 1)}
}

// DefaultSubscribeInterval is the longest pause before a failed subscription is tried
// again, when hypervisor.cxo_subscribe_interval is unset.
const DefaultSubscribeInterval = 5 * time.Minute

// TabCloseGrace keeps a cycle running after refcount zero, to smooth over tab switching.
const TabCloseGrace = 10 * time.Second

// FirstSyncTimeout bounds the wait for the first Root. It rides out a dmsg reconnect but
// lets a UI acquire on a dead publisher miss in about 10s.
const FirstSyncTimeout = 10 * time.Second

// largeFeedFirstSyncTimeout is the first-Root wait for big deep trees (all-transports,
// sd-services, tpd-metrics), which over dmsg often never sync within 10s.
const largeFeedFirstSyncTimeout = 45 * time.Second

// FeedFirstSyncTimeout returns the first-Root wait for a feed.
func FeedFirstSyncTimeout(f Feed) time.Duration {
	switch f {
	case FeedTPDAllTransports, FeedTPDRouting, FeedSDServices, FeedTPDMetrics:
		return largeFeedFirstSyncTimeout
	}
	return FirstSyncTimeout
}

// NewManager builds an idle manager. interval <= 0 means DefaultSubscribeInterval, and a
// nil deps.Log gets a default logger.
func NewManager(deps Deps, interval time.Duration) *Manager {
	if interval <= 0 {
		interval = DefaultSubscribeInterval
	}
	log := deps.Log
	if log == nil {
		log = logging.MustGetLogger("cxosub")
	}
	return &Manager{
		deps:     deps,
		log:      log,
		interval: interval,
		grace:    TabCloseGrace,
		feeds:    make(map[Feed]*managedFeed),
	}
}

// dmsgClient returns the live dmsg client via the injected accessor,
// or nil if none was injected.
func (m *Manager) dmsgClient() *dmsg.Client {
	if m.deps.Dmsg == nil {
		return nil
	}
	return m.deps.Dmsg()
}

// feedSpec resolves a feed via the injected resolver.
func (m *Manager) feedSpec(fk Feed) (cipher.PubKey, uint16, string, error) {
	if m.deps.FeedSpec == nil {
		return cipher.PubKey{}, 0, "", errors.New("no feed resolver configured")
	}
	return m.deps.FeedSpec(fk)
}

// AcquireFor refcounts the feeds a tab needs and starts a sync on first acquire. The
// snapshot may not be ready yet, so callers fall back to HTTP on a miss.
func (m *Manager) AcquireFor(tab Tab) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, fk := range tabFeedDeps[tab] {
		m.acquireFeedLocked(fk)
	}
}

// ReleaseFor drops the tab's feed refcounts. A feed at zero stops after the grace period
// unless AcquireFor is called again.
func (m *Manager) ReleaseFor(tab Tab) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, fk := range tabFeedDeps[tab] {
		m.releaseFeedLocked(fk)
	}
}

// Get returns the cached body and last sync time. ok=false means no snapshot yet, and
// the caller should fall back to HTTP.
func (m *Manager) Get(feed Feed, path string) ([]byte, time.Time, bool) {
	if m == nil {
		return nil, time.Time{}, false
	}
	m.mu.Lock()
	f, ok := m.feeds[feed]
	m.mu.Unlock()
	if !ok || f == nil {
		return nil, time.Time{}, false
	}
	f.snapMu.RLock()
	defer f.snapMu.RUnlock()
	if f.snapshot == nil {
		return nil, time.Time{}, false
	}
	body, ok := f.snapshot[path]
	if !ok || len(body) == 0 {
		return nil, time.Time{}, false
	}
	out := make([]byte, len(body))
	copy(out, body)
	return out, f.lastSyncAt, true
}

// SyncedAt is Get without copying the body, so a caller can rebuild a derived cache only
// when the snapshot advances.
func (m *Manager) SyncedAt(feed Feed, path string) (time.Time, bool) {
	if m == nil {
		return time.Time{}, false
	}
	m.mu.Lock()
	f, ok := m.feeds[feed]
	m.mu.Unlock()
	if !ok || f == nil {
		return time.Time{}, false
	}
	f.snapMu.RLock()
	defer f.snapMu.RUnlock()
	if f.snapshot == nil {
		return time.Time{}, false
	}
	if body, ok := f.snapshot[path]; !ok || len(body) == 0 {
		return time.Time{}, false
	}
	return f.lastSyncAt, true
}

// Walk calls fn for every cached (path, body) under prefix, or returns false with no
// snapshot. fn must copy any bytes it keeps.
func (m *Manager) Walk(feed Feed, prefix string, fn func(path string, body []byte) bool) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	f, ok := m.feeds[feed]
	m.mu.Unlock()
	if !ok || f == nil {
		return false
	}
	// A snapshot is replaced, never changed, so fn runs without the lock. It
	// may then call SyncedAt, which deadlocked with a sync waiting to write.
	f.snapMu.RLock()
	snapshot := f.snapshot
	f.snapMu.RUnlock()
	if len(snapshot) == 0 {
		return false
	}
	for path, body := range snapshot {
		if prefix != "" && !hasPathPrefix(path, prefix) {
			continue
		}
		if !fn(path, body) {
			return true
		}
	}
	return true
}

// Close stops every active cycle and drops every snapshot. Called
// from the host's shutdown sequence.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	feeds := make([]*managedFeed, 0, len(m.feeds))
	for _, f := range m.feeds {
		if f.stopTimer != nil {
			f.stopTimer.Stop()
			f.stopTimer = nil
		}
		feeds = append(feeds, f)
	}
	m.feeds = make(map[Feed]*managedFeed)
	m.closed = true
	m.mu.Unlock()
	for _, f := range feeds {
		if f.cancel != nil {
			f.cancel()
		}
		if f.done != nil {
			<-f.done
		}
	}
}

// FeedStatus is one row of Manager.Status, enough to tell an empty snapshot from a cycle
// that never ran or keeps failing. `cli visor cxo status` shows it.
type FeedStatus struct {
	// Feed is the FeedXxx constant's stable string name (matches the
	// label FeedString returns).
	Feed string
	// PeerPK is the publisher's PK (or empty if not configured).
	PeerPK string
	// DmsgPort is the publisher's CXO port.
	DmsgPort uint16
	// Prefix is the TreeStore path prefix this feed walks under.
	Prefix string
	// SnapshotPaths is the number of (path, body) entries currently
	// cached. 0 + LastSyncAt zero means "no cycle has ever completed".
	SnapshotPaths int
	// SnapshotBytes is the sum of body lengths in the snapshot. Quick
	// "how much memory is this feed using" check.
	SnapshotBytes int
	// LastSyncAt is the wall-clock time of the most recent successful
	// sync. Zero when no cycle has ever finished cleanly.
	LastSyncAt time.Time
	// LastErr is the sticky last error from syncOnce, cleared on
	// success. Empty when the most recent cycle worked.
	LastErr string
	// Refcount is the number of holders that have currently AcquireFor'd
	// this feed without releasing it. >0 means a cycle is running.
	Refcount int
	// CycleRunning is true while the per-feed goroutine is alive (i.e.
	// inside its tick loop). Goes false during the grace-period close.
	CycleRunning bool
	// SpecErr is set if the publisher could not be resolved, so the feed cannot sync until
	// the host config is fixed.
	SpecErr string
	// LastSyncCachePaths is len(sub.cache) before the last close. Zero means an empty Root,
	// and >0 with SnapshotPaths=0 means the copy or prefix filter dropped everything.
	LastSyncCachePaths int
	// LastSyncCacheSampleKeys is up to 5 cache keys, to check that the publisher writes the
	// paths the prefix expects.
	LastSyncCacheSampleKeys []string
}

// Status returns every feed ever acquired, so a missing one never started a cycle.
// Safe on a nil receiver.
func (m *Manager) Status() []FeedStatus {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	out := make([]FeedStatus, 0, len(m.feeds))
	for fk, f := range m.feeds {
		st := FeedStatus{Feed: FeedString(fk)}
		if pk, port, prefix, err := m.feedSpec(fk); err != nil {
			st.SpecErr = err.Error()
		} else {
			st.PeerPK = pk.Hex()
			st.DmsgPort = port
			st.Prefix = prefix
		}
		st.Refcount = f.refcount
		st.CycleRunning = f.cancel != nil
		f.snapMu.RLock()
		st.SnapshotPaths = len(f.snapshot)
		for _, body := range f.snapshot {
			st.SnapshotBytes += len(body)
		}
		st.LastSyncAt = f.lastSyncAt
		if f.lastErr != nil {
			st.LastErr = f.lastErr.Error()
		}
		st.LastSyncCachePaths = f.lastSyncCachePaths
		if len(f.lastSyncCacheKeys) > 0 {
			st.LastSyncCacheSampleKeys = append([]string(nil), f.lastSyncCacheKeys...)
		}
		f.snapMu.RUnlock()
		out = append(out, st)
	}
	m.mu.Unlock()
	return out
}

// RefreshNow syncs a feed and blocks until it succeeds, fails or ctx ends, returning the
// status after the attempt. It leaves any AcquireFor cycle alone.
func (m *Manager) RefreshNow(ctx context.Context, feed Feed) (FeedStatus, error) {
	if m == nil {
		return FeedStatus{}, errors.New("cxo manager not initialized (no DMSG client?)")
	}
	m.mu.Lock()
	f, ok := m.feeds[feed]
	if !ok {
		f = newManagedFeed()
		m.feeds[feed] = f
	}
	// A running cycle holds syncMu and the port for life, so syncOnce would block forever.
	// Wait for its snapshot instead.
	cycleRunning := f.cancel != nil
	m.mu.Unlock()

	if cycleRunning {
		m.waitForSnapshot(ctx, feed, f)
	} else {
		m.syncOnce(ctx, feed, f)
	}
	st := m.statusFor(feed, f)
	f.snapMu.RLock()
	defer f.snapMu.RUnlock()
	return st, f.lastErr
}

// waitForSnapshot waits for the live cycle to fill the snapshot, until ctx ends or the
// first-sync timeout elapses. RefreshNow uses it.
func (m *Manager) waitForSnapshot(ctx context.Context, feed Feed, f *managedFeed) {
	f.snapMu.RLock()
	has := len(f.snapshot) > 0
	f.snapMu.RUnlock()
	if has {
		return
	}
	deadline := time.NewTimer(FeedFirstSyncTimeout(feed))
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-tick.C:
			f.snapMu.RLock()
			has := len(f.snapshot) > 0
			f.snapMu.RUnlock()
			if has {
				return
			}
		}
	}
}

// statusFor builds one feed's FeedStatus, shared by Status and RefreshNow.
func (m *Manager) statusFor(fk Feed, f *managedFeed) FeedStatus {
	st := FeedStatus{Feed: FeedString(fk)}
	if pk, port, prefix, err := m.feedSpec(fk); err != nil {
		st.SpecErr = err.Error()
	} else {
		st.PeerPK = pk.Hex()
		st.DmsgPort = port
		st.Prefix = prefix
	}
	m.mu.Lock()
	st.Refcount = f.refcount
	st.CycleRunning = f.cancel != nil
	m.mu.Unlock()
	f.snapMu.RLock()
	st.SnapshotPaths = len(f.snapshot)
	for _, body := range f.snapshot {
		st.SnapshotBytes += len(body)
	}
	st.LastSyncAt = f.lastSyncAt
	if f.lastErr != nil {
		st.LastErr = f.lastErr.Error()
	}
	st.LastSyncCachePaths = f.lastSyncCachePaths
	if len(f.lastSyncCacheKeys) > 0 {
		st.LastSyncCacheSampleKeys = append([]string(nil), f.lastSyncCacheKeys...)
	}
	f.snapMu.RUnlock()
	return st
}

// FeedString returns the stable label of a feed, so RPC clients need not import Feed.
func FeedString(feed Feed) string {
	switch feed {
	case FeedTPDMetrics:
		return "tpd-metrics"
	case FeedTPDUptime:
		return "tpd-uptime"
	case FeedSDServices:
		return "sd-services"
	case FeedDMSGDClientsByServer:
		return "dmsgd-clients-by-server"
	case FeedTPDAllTransports:
		return "tpd-all-transports"
	case FeedTPDStats:
		return "tpd-stats"
	case FeedTPDRouting:
		return "tpd-routing"
	case FeedARReach:
		return "ar-reach"
	case FeedTPDVisorBW:
		return "tpd-visorbw"
	case FeedARBindings:
		return "ar-bindings"
	case FeedTPDPerKey:
		return "tpd-perkey"
	}
	return fmt.Sprintf("feed#%d", feed)
}

// FeedFromString is the inverse of FeedString. Returns ok=false
// for any unrecognized name.
func FeedFromString(name string) (Feed, bool) {
	switch name {
	case "tpd-metrics":
		return FeedTPDMetrics, true
	case "tpd-uptime":
		return FeedTPDUptime, true
	case "sd-services":
		return FeedSDServices, true
	case "dmsgd-clients-by-server":
		return FeedDMSGDClientsByServer, true
	case "tpd-all-transports":
		return FeedTPDAllTransports, true
	case "tpd-stats":
		return FeedTPDStats, true
	case "tpd-routing":
		return FeedTPDRouting, true
	case "ar-reach":
		return FeedARReach, true
	case "tpd-visorbw":
		return FeedTPDVisorBW, true
	case "ar-bindings":
		return FeedARBindings, true
	case "tpd-perkey":
		return FeedTPDPerKey, true
	}
	return 0, false
}

// LastError returns the feed's last sync error, or nil after a success or before any run.
func (m *Manager) LastError(feed Feed) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	f, ok := m.feeds[feed]
	m.mu.Unlock()
	if !ok || f == nil {
		return nil
	}
	f.snapMu.RLock()
	defer f.snapMu.RUnlock()
	return f.lastErr
}

// LastSync returns the last successful sync time, or zero if none, usable as a snapshot
// version. Safe on a nil receiver.
func (m *Manager) LastSync(feed Feed) time.Time {
	if m == nil {
		return time.Time{}
	}
	m.mu.Lock()
	f, ok := m.feeds[feed]
	m.mu.Unlock()
	if !ok || f == nil {
		return time.Time{}
	}
	f.snapMu.RLock()
	defer f.snapMu.RUnlock()
	return f.lastSyncAt
}

func (m *Manager) filled(feed Feed) bool {
	m.mu.Lock()
	f, ok := m.feeds[feed]
	m.mu.Unlock()
	if !ok || f == nil {
		return false
	}
	f.snapMu.RLock()
	defer f.snapMu.RUnlock()
	return f.filled
}

// WaitForFirstSync waits for a sync from a whole Root, not salvaged leaves. Keep the
// AcquireFor reference held, or the fill being waited on is torn down.
func (m *Manager) WaitForFirstSync(ctx context.Context, feed Feed, timeout time.Duration) bool {
	if m == nil {
		return false
	}
	if m.filled(feed) {
		return true
	}
	deadline := time.Now().Add(timeout)
	// Poll rather than plumb a condition variable through the feed state:
	// this runs once on a cold cache, not on the hot path.
	const pollEvery = 250 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(pollEvery):
		}
		if m.filled(feed) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// Pin takes a permanent reference so a constantly read feed is not torn down and
// re-handshaked between reads. Idempotent, and released only by Close.
func (m *Manager) Pin(fk Feed) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pinned[fk] {
		return
	}
	if m.pinned == nil {
		m.pinned = make(map[Feed]bool)
	}
	m.pinned[fk] = true
	m.acquireFeedLocked(fk)
}

// acquireFeedLocked must be called under m.mu.
func (m *Manager) acquireFeedLocked(fk Feed) {
	if m.closed {
		return
	}
	f, ok := m.feeds[fk]
	if !ok {
		f = newManagedFeed()
		m.feeds[fk] = f
	}
	f.refcount++
	if f.stopTimer != nil {
		f.stopTimer.Stop()
		f.stopTimer = nil
	}
	if f.cancel == nil {
		// cancel is stored on the feed and called by the grace timer or Close, which gosec
		// cannot see.
		ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec
		f.cancel = cancel
		done := make(chan struct{})
		f.done = done
		// Hand the goroutine the channel it owns rather than letting it
		// re-read f.done on the way out — see cycleLoop.
		go m.cycleLoop(ctx, fk, f, done)
	}
}

// releaseFeedLocked must be called under m.mu.
func (m *Manager) releaseFeedLocked(fk Feed) {
	f, ok := m.feeds[fk]
	if !ok {
		return
	}
	if f.refcount > 0 {
		f.refcount--
	}
	if f.refcount > 0 {
		return
	}
	// refcount hit zero — schedule cycle stop after grace. A fresh
	// acquire before the timer fires cancels it.
	if f.stopTimer != nil {
		return
	}
	feed := fk
	f.stopTimer = time.AfterFunc(m.graceFor(fk), func() {
		m.mu.Lock()
		ff, ok := m.feeds[feed]
		if !ok || ff.refcount > 0 {
			if ff != nil {
				ff.stopTimer = nil
			}
			m.mu.Unlock()
			return
		}
		cancel := ff.cancel
		done := ff.done
		ff.cancel = nil
		ff.done = nil
		ff.stopTimer = nil
		if cancel != nil {
			cancel()
		}
		if feed == FeedTPDMetrics {
			ff.snapshotDrop()
		}
		m.mu.Unlock()
		if done != nil {
			<-done
		}
	})
}

// cycleLoop keeps one live subscriber per held feed and retries with backoff. done is
// owned by this call, since reading f.done back races stop and restart and panics.
func (m *Manager) cycleLoop(ctx context.Context, fk Feed, f *managedFeed, done chan struct{}) {
	defer close(done)
	backoff := initialLiveRetry
	for {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		err := m.liveServe(ctx, fk, f)
		if time.Since(start) > m.interval {
			backoff = initialLiveRetry // it ran well for a while
		}
		if err != nil && ctx.Err() == nil {
			if errors.Is(err, errSessionRestart) {
				backoff = initialLiveRetry
				continue
			}
			f.recordErr(err)
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > m.interval {
			backoff = m.interval
		}
	}
}

// initialLiveRetry is the first backoff after a failed subscribe/first-
// Root before liveServe is retried; it doubles up to m.interval.
const initialLiveRetry = 5 * time.Second

// liveServe holds one subscriber until ctx ends, re-walking on each Root, and errors only
// if setup or the first Root fails. It holds syncMu to own the port.
func (m *Manager) liveServe(ctx context.Context, fk Feed, f *managedFeed) error {
	f.syncMu.Lock()
	defer f.syncMu.Unlock()

	dmsgC := m.dmsgClient()
	if dmsgC == nil {
		return errors.New("dmsg client not ready")
	}
	peerPK, port, prefix, err := m.feedSpec(fk)
	if err != nil {
		return err
	}
	window := f.metricsWindowOpen(fk, time.Now())
	defer window.close()
	sub, err := treestore.NewSubscriber(dmsgcxo.Network{Client: dmsgC, Dialer: m.deps.Dial}, peerPK, treestore.SubConfig{
		InMemoryDB:  true,
		DmsgPort:    port,
		SubtreeSkip: window.skip,
	})
	if err != nil {
		return fmt.Errorf("create subscriber: %w", err)
	}
	sub.SetPrefixes([]string{prefix})
	// A Root whose tree is incomplete locally stays that way for this store,
	// so return and let cycleLoop start over with a fresh subscriber.
	incomplete := make(chan error, 1)
	sub.OnFillError(func(err error) {
		f.recordErr(err)
		if errors.Is(err, treestore.ErrIncompleteRoot) {
			select {
			case incomplete <- err:
			default:
			}
		}
	})
	defer func() { _ = sub.Close() }() //nolint:errcheck

	// Buffered(1) so a burst of Roots coalesces into a single pending
	// re-walk (natural debounce → bounds subscriber CPU on chatty feeds).
	updateCh := make(chan struct{}, 1)
	sub.OnChange(func() {
		select {
		case updateCh <- struct{}{}:
		default:
		}
	})

	if err := sub.Connect(ctx, peerPK); err != nil {
		return fmt.Errorf("dial publisher: %w", err)
	}

	// The CXO node bounds a first fill itself, so wait for it. Tearing down after
	// syncTimeout would discard all progress, and slow feeds would never sync.
	syncTimeout := FeedFirstSyncTimeout(fk)
	slow := time.NewTimer(syncTimeout)
	defer slow.Stop()
	giveUp := time.NewTimer(node.MaxTotalFillTime + syncTimeout)
	defer giveUp.Stop()
firstRoot:
	for {
		select {
		case <-updateCh:
			m.walkIntoSnapshot(ctx, sub, prefix, f, window.days)
			break firstRoot
		case <-slow.C:
			f.recordErr(fmt.Errorf("still waiting for the first Root after %s", syncTimeout))
		case <-giveUp.C:
			return fmt.Errorf("no Root after %s", node.MaxTotalFillTime+syncTimeout)
		case err := <-incomplete:
			return err
		case <-f.restart:
			return errSessionRestart
		case <-window.passed:
			return errSessionRestart
		case <-ctx.Done():
			return nil
		}
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-updateCh:
			m.walkIntoSnapshot(ctx, sub, prefix, f, window.days)
		case err := <-incomplete:
			return err
		case <-f.restart:
			return errSessionRestart
		case <-window.passed:
			return errSessionRestart
		}
	}
}

// walkIntoSnapshot replaces the snapshot from the subscriber's cache under prefix, and
// records cache stats while the subscriber is open.
func (m *Manager) walkIntoSnapshot(ctx context.Context, sub *treestore.Subscriber, prefix string, f *managedFeed, days int) {
	snapshot := make(map[string][]byte)
	sub.WalkShared(prefix, func(path string, body []byte) bool {
		// The snapshot shares the subscriber cache values, which are never
		// modified in place, so the feed is held once.
		snapshot[path] = body
		return true
	})
	cacheSize, cacheKeys := sub.CacheSizeAndSampleKeys(5)
	filled, fillErr := sub.FillState()
	f.snapMu.Lock()
	defer f.snapMu.Unlock()
	if ctx.Err() != nil {
		return // released, and the snapshot may be dropped already
	}
	f.snapshot = snapshot
	f.lastSyncAt = time.Now()
	f.lastSyncCachePaths = cacheSize
	f.lastSyncCacheKeys = cacheKeys
	f.lastErr = fillErr
	f.filled = filled && days >= f.metricsDays
}

// syncOnce runs one subscribe, first Root, snapshot and close cycle. On error the old
// snapshot stays.
func (m *Manager) syncOnce(ctx context.Context, fk Feed, f *managedFeed) {
	// syncOnce binds a fixed dmsg port, so calls per feed must not overlap. See
	// managedFeed.syncMu.
	f.syncMu.Lock()
	defer f.syncMu.Unlock()

	dmsgC := m.dmsgClient()
	if dmsgC == nil {
		f.recordErr(errors.New("dmsg client not ready"))
		return
	}
	peerPK, port, prefix, err := m.feedSpec(fk)
	if err != nil {
		f.recordErr(err)
		return
	}

	window := f.metricsWindowOpen(fk, time.Now())
	defer window.close()
	sub, err := treestore.NewSubscriber(dmsgcxo.Network{Client: dmsgC, Dialer: m.deps.Dial}, peerPK, treestore.SubConfig{
		InMemoryDB:  true,
		DmsgPort:    port,
		SubtreeSkip: window.skip,
	})
	if err != nil {
		f.recordErr(fmt.Errorf("create subscriber: %w", err))
		return
	}
	sub.SetPrefixes([]string{prefix})
	sub.OnFillError(f.recordErr)

	rootCh := make(chan struct{}, 1)
	sub.OnChange(func() {
		select {
		case rootCh <- struct{}{}:
		default:
		}
	})

	if err := sub.Connect(ctx, peerPK); err != nil {
		_ = sub.Close() //nolint:errcheck
		f.recordErr(fmt.Errorf("dial publisher: %w", err))
		return
	}

	syncTimeout := FeedFirstSyncTimeout(fk)
	select {
	case <-rootCh:
		// First Root arrived — proceed to snapshot.
	case <-time.After(syncTimeout):
		_ = sub.Close() //nolint:errcheck
		f.recordErr(fmt.Errorf("timeout waiting for Root after %s", syncTimeout))
		return
	case <-ctx.Done():
		_ = sub.Close() //nolint:errcheck
		return
	}

	snapshot := make(map[string][]byte)
	sub.WalkShared(prefix, func(path string, body []byte) bool {
		// The snapshot shares the subscriber cache values, which are never
		// modified in place, so the feed is held once.
		snapshot[path] = body
		return true
	})
	// Read cache stats before Close. Cache>0 with an empty snapshot means the filter or copy
	// dropped all, and both zero means an empty Root.
	cacheSize, cacheKeys := sub.CacheSizeAndSampleKeys(5)
	filled, fillErr := sub.FillState()
	_ = sub.Close() //nolint:errcheck

	f.snapMu.Lock()
	f.snapshot = snapshot
	f.lastSyncAt = time.Now()
	f.lastSyncCachePaths = cacheSize
	f.lastSyncCacheKeys = cacheKeys
	f.lastErr = fillErr
	f.filled = filled && window.days >= f.metricsDays
	f.snapMu.Unlock()
}

// recordErr stores the error on the feed for LastError to surface.
// Does not touch the snapshot — the previous one stays in place.
func (f *managedFeed) recordErr(err error) {
	f.snapMu.Lock()
	f.lastErr = err
	f.snapMu.Unlock()
}

// hasPathPrefix matches treestore.HasPrefix. An empty prefix matches all, and a prefix
// must end at a path segment boundary.
func hasPathPrefix(path, prefix string) bool {
	if prefix == "" {
		return true
	}
	if path == prefix {
		return true
	}
	if len(path) <= len(prefix) {
		return false
	}
	if path[:len(prefix)] != prefix {
		return false
	}
	// Allow either the prefix already includes a trailing '/', or the
	// next char in path is '/'.
	last := prefix[len(prefix)-1]
	if last == '/' {
		return true
	}
	return path[len(prefix)] == '/'
}
