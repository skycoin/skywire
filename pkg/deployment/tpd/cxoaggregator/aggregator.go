// Package cxoaggregator pkg/deployment/tpd/cxoaggregator/aggregator.go c3-net-discovery
//
// Mirrors visors' TreeStore feeds into TPD's redis. Visors dial in via AnnounceTo and TPD
// subscribes back, so a visor restart needs no staleness detection.
package cxoaggregator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"hash/fnv"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoaggregate"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/node"
	cxotransport "github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/telemetrywire"
	"github.com/skycoin/skywire/pkg/transport"
)

// Sink receives per-transport updates from visor feeds. Metadata methods also update the DHT
// mirror, so root.go composes an adapter over redis and the API.
type Sink interface {
	UpdateBandwidth(ctx context.Context, transportID string, reporterPK cipher.PubKey, sent, recv uint64, tpType string) error
	UpdateLatency(ctx context.Context, transportID string, minMS, maxMS, avgMS float64, tpType string) error
	// UpdateThroughput records a transport's peak goodput estimate (bytes/sec), which the byte
	// counters cannot give. Last writer wins with a peak-preserving max.
	UpdateThroughput(ctx context.Context, transportID string, reporterPK cipher.PubKey, bps float64) error
	// at is the visor's observation time (snap.SampledAt), so a late heartbeat still credits
	// the slot the visor was online in.
	RecordTransportHeartbeat(ctx context.Context, tpID uuid.UUID, tpType string, at time.Time) error
	// IngestTransportTimeline OR-merges a visor's 36-byte uptime bitmap into the timeline for
	// (tpID, date), from transports/<id>/<date>/timeline leaves.
	IngestTransportTimeline(ctx context.Context, tpID uuid.UUID, date string, bitmap []byte) error
	// RegisterTransportFromCXO applies a transports/<uuid>/entry leaf. It MUST verify reporter is
	// an edge of the entry, like the HTTP SW-Sig auth.
	RegisterTransportFromCXO(ctx context.Context, entry *transport.Entry, reporter cipher.PubKey, version string) error
	// DeregisterTransportFromCXO applies a tombstone. It MUST verify reporter is an edge of the
	// entry, and an unknown ID is a no-op.
	DeregisterTransportFromCXO(ctx context.Context, id uuid.UUID, reporter cipher.PubKey) error
	// ReconcileTransportsFromCXO applies a visor's transports/list. It registers the entries
	// where reporter is an edge and deregisters the absent ones.
	ReconcileTransportsFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string) error
	// RefreshTransportsFromCXO registers and refreshes a CACHED list after a failed fetch but
	// deletes nothing, as absences may only mean "created since".
	RefreshTransportsFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string) error
}

// BandwidthSink is an alias for callers that only need the bandwidth half.
// Deprecated: use Sink. Kept so external embedders keep compiling.
type BandwidthSink = Sink

// liveSnapshot is the legacy transports/<uuid>/current leaf of older visors, mirroring
// pkg/visor/stats.LiveSnapshot. Keep renames in sync. Shards take precedence.
type liveSnapshot struct {
	SentBytes     uint64    `json:"sent_bytes"`
	RecvBytes     uint64    `json:"recv_bytes"`
	ThroughputBps float64   `json:"throughput_bps,omitempty"`
	LatencyMinMS  float64   `json:"latency_min_ms,omitempty"`
	LatencyMaxMS  float64   `json:"latency_max_ms,omitempty"`
	LatencyAvgMS  float64   `json:"latency_avg_ms,omitempty"`
	SampledAt     time.Time `json:"sampled_at"`
	Type          string    `json:"type,omitempty"`
}

// transportEntryLeaf is the transports/<uuid>/entry leaf, an Entry plus visor version. The
// publisher in pkg/transport/manager.go must publish the same JSON.
type transportEntryLeaf struct {
	Version string           `json:"version,omitempty"`
	Entry   *transport.Entry `json:"entry"`
}

// transportListLeaf is the transports/list leaf, the full set plus build version. It must
// match publishTPDList in pkg/transport/manager.go.
type transportListLeaf struct {
	Version string             `json:"version,omitempty"`
	Entries []*transport.Entry `json:"entries,omitempty"` // legacy full form (pre-compact visors)
	// Compact rows hold only remote edge and type, rebuilt with transport.EntryFromCompact.
	// Older visors publish Entries instead.
	Compact []transport.CompactEntry `json:"c,omitempty"`
}

// decodeTransportList unmarshals a list leaf. The compact rows are counted
// first so the slice is allocated once instead of regrown by the decoder.
func decodeTransportList(leaf []byte, list *transportListLeaf) error {
	if n := bytes.Count(leaf, []byte("},{")); n > 0 {
		list.Compact = make([]transport.CompactEntry, 0, n+1)
	}
	return json.Unmarshal(leaf, list)
}

// entries returns the full entry set, rebuilt from the compact rows against reporter if
// present, else the legacy Entries.
func (l *transportListLeaf) entries(reporter cipher.PubKey) []*transport.Entry {
	if len(l.Compact) > 0 {
		out := make([]*transport.Entry, 0, len(l.Compact))
		for _, ce := range l.Compact {
			out = append(out, transport.EntryFromCompact(reporter, ce))
		}
		return out
	}
	return l.Entries
}

// tombstoneLeaf is the transports/<uuid>/tombstone leaf. TPD deletes on receipt and does not
// order by the timestamp.
type tombstoneLeaf struct {
	DeletedAt time.Time `json:"deleted_at"`
}

// Config configures the Aggregator. The SecKey is a required argument of New, as an optional
// field was left unset and visors refused the subscribe (#4569, #4168).
type Config struct {
	// ReconcileInterval is how often connections are re-scanned to subscribe to each remote
	// PK's feed. Defaults to 30s.
	ReconcileInterval time.Duration
	// CleanupInterval is how often superseded Roots are pruned and freed objects swept, or the
	// store grows without bound. Defaults to 2m.
	CleanupInterval time.Duration
	// MaxFillingTime aborts a fill that fetches no object for this long, releasing a dead peer's
	// pinned objects without killing big slow Roots. Defaults to 90s.
	MaxFillingTime time.Duration
	// MaxTotalFillTime is the hard ceiling on one Root's fill, against peers that dribble. Must
	// exceed MaxFillingTime. Defaults to 5m.
	MaxTotalFillTime time.Duration
	// Logger overrides the default tagged logger.
	Logger *logging.Logger
	// InMemoryDB / DataDir control CXO storage. The default is in memory, as redis is the
	// authoritative store.
	InMemoryDB bool
	DataDir    string
	// Node, when set, is the host's CXO node on this port to attach to
	// (see cxoaggregate.Options.Node).
	Node *node.Node
	// DmsgPort is the CXO listen port, 0 for cxotransport.DefaultCXOPort (50). The tp-list feed
	// (skyenv.DmsgVisorTPListCXOPort) needs its own node or one PK's Roots flap.
	DmsgPort uint16
	// TelemetryApplyEvery is how often one edge's report of a transport is stored. Zero means
	// 15 min, and SetTelemetryApplyEvery changes it later (telemetry_pace.go).
	TelemetryApplyEvery time.Duration
}

// Aggregator is the CXO subscriber of the visor-stats path. It owns one CXO Node on DMSG and
// OnRootFilled walks each tree to feed BandwidthSink.
type Aggregator struct {
	// core is the shared lifecycle, the node, subscribe loop, orphan reclaim and cleanup. See
	// pkg/cxo/cxoaggregate.
	core *cxoaggregate.Core
	// cxoNode caches core.Node(), so dispatch tests can use a bare in-memory node without a
	// dmsg client.
	cxoNode *node.Node
	sink    Sink
	log     *logging.Logger

	mu sync.Mutex

	// dialing guards in-flight dial-backs so the heartbeat cadence can't
	// storm ConnectPK for the same visor. Keyed by feed PK. Guarded by mu.
	dialing map[skycipher.PubKey]struct{}

	// fetching allows one targeted discovery fetch per feed PK at a time. Guarded by mu.
	fetching map[skycipher.PubKey]struct{}

	// lastList caches each reporter's last good list, re-applied after a failed fetch to beat
	// the redis TTL. Dropped with the feed. Guarded by mu.
	lastList map[skycipher.PubKey]cachedList

	// ingest bounds how many store writes run at once across all feeds (see
	// maxConcurrentIngest). Nil means unbounded (tests build bare Aggregators).
	ingest chan struct{}

	// tel skips re-applying telemetry shards a Root re-delivers unchanged and
	// paces uptime heartbeats (see telemetry_dedup.go).
	tel telemetryState
	// pace holds telemetry back to one apply per window (telemetry_pace.go).
	pace telemetryPacer
	// ckPace holds checkpoint rows between open phases (checkpoints.go).
	ckPace checkpointPacer
	// ckClock replaces time.Now for the checkpoint phases in tests.
	ckClock func() time.Time
	runOnce sync.Once

	// roots holds each reporter's last fully applied tree hash and time, to skip repeats (see
	// rootIsRepeat). Guarded by rootsMu, and the zero value is usable.
	rootsMu sync.Mutex
	roots   map[cipher.PubKey]appliedRoot

	// hub hands the registration leaves on visors' system feeds to the
	// services registered in this process (cxoaggregate.RegisterFeedConsumer).
	hub cxoaggregate.Hub
	// stopRunning ends this aggregator's count in cxoaggregate.AggregatorRunning.
	stopRunning atomic.Pointer[func()]
	// stopFlushing ends flushPaced and waits for its last write.
	stopFlushing atomic.Pointer[func()]
}

// maxConcurrentIngest caps concurrent dispatches and reconciles so a shared beat cannot
// drain the redis pool. Waiting stalls the feed's fill as backpressure.
const maxConcurrentIngest = 8

// telemetryShardTimeout bounds applying one telemetry shard's rows.
var telemetryShardTimeout = 10 * time.Second

// dispatchLeafSlot dispatches one leaf outside a Root walk, under its own
// ingest slot.
func (a *Aggregator) dispatchLeafSlot(path string, leaf []byte, reporter cipher.PubKey) {
	defer a.acquireIngest()()
	a.dispatchLeaf(path, leaf, reporter, false)
}

// acquireIngest blocks for an ingest slot and returns its release.
func (a *Aggregator) acquireIngest() func() {
	if a.ingest == nil {
		return func() {}
	}
	a.ingest <- struct{}{}
	return func() { <-a.ingest }
}

// cachedList is the last good decoded transport-list snapshot for a
// reporter, kept so a failed targeted fetch can re-apply it (fallback #2).
type cachedList struct {
	entries []*transport.Entry
	version string
	// sum hashes the leaf bytes it was decoded from: a Root whose leaf is
	// unchanged (a visor republishes every heartbeat) reuses entries.
	sum uint64
}

// ensureConnTimeout bounds each dial-back to a visor's CXO node so an
// unreachable visor doesn't pin a goroutine.
const ensureConnTimeout = 20 * time.Second

// tpdListLeafName is the top-level tp-list leaf (tpdListPath in pkg/transport/manager.go),
// a direct child of the Root so a truncated partial fill still reaches it.
const tpdListLeafName = "tp-list"

// maxTargetedFetchObjects caps objects the targeted fetch requests for one Root, so a
// crafted deep index cannot drive unbounded requests.
const maxTargetedFetchObjects = 64

// targetedFetchTimeout bounds a whole targeted fetch, so a slow-drip peer cannot pin the
// goroutine.
const targetedFetchTimeout = 30 * time.Second

// errTargetedFetchBudget is returned by boundedGetter once the object or time budget is
// spent, which unwinds the walk cleanly.
var errTargetedFetchBudget = errors.New("cxoaggregator: targeted discovery fetch budget exceeded")

// New builds an Aggregator on the cxoaggregate core. sk must be TPD's service key, so the
// node PK is the one visors allowlist, or they all reject the subscribe.
func New(dmsgC *dmsg.Client, sk cipher.SecKey, sink Sink, conf Config) (*Aggregator, error) {
	if conf.ReconcileInterval <= 0 {
		conf.ReconcileInterval = 30 * time.Second
	}
	if conf.CleanupInterval <= 0 {
		conf.CleanupInterval = 2 * time.Minute
	}
	if conf.MaxFillingTime <= 0 {
		conf.MaxFillingTime = 90 * time.Second
	}
	if conf.MaxTotalFillTime <= conf.MaxFillingTime {
		conf.MaxTotalFillTime = 5 * time.Minute
	}
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("tpd-cxo-aggregator")
	}
	dmsgPort := conf.DmsgPort
	if dmsgPort == 0 {
		dmsgPort = cxotransport.DefaultCXOPort
	}

	a := &Aggregator{
		sink:     sink,
		log:      conf.Logger,
		fetching: make(map[skycipher.PubKey]struct{}),
		lastList: make(map[skycipher.PubKey]cachedList),
		ingest:   make(chan struct{}, maxConcurrentIngest),
	}
	a.pace.setWindow(conf.TelemetryApplyEvery)

	core, err := cxoaggregate.New(dmsgC, sk, dmsgPort, cxoaggregate.Options{
		ReconcileInterval: conf.ReconcileInterval,
		CleanupInterval:   conf.CleanupInterval,
		// Cap hung fills below the 10m node default so flapping peers release memory in seconds
		// (see Config.MaxFillingTime).
		MaxFillingTime:   conf.MaxFillingTime,
		MaxTotalFillTime: conf.MaxTotalFillTime,
		Logger:           conf.Logger,
		LogTag:           "CXO aggregator",
		InMemoryDB:       conf.InMemoryDB,
		DataDir:          conf.DataDir,
		Node:             conf.Node,
		NodeConfig: func(cfg *node.Config) {
			// Send the cxo logger to stderr, or fill and handshake failures are invisible. Debug follows
			// the global log level, so INFO prod gets nothing extra.
			cfg.Logger.Output = os.Stderr
			cfg.Logger.Prefix = "[tpd-cxo-aggregator:node] "
			// Asked per line, so a log level changed at runtime takes
			// effect without rebuilding the node.
			cfg.Logger.DebugIf = func() bool { return logging.GetLevel() >= logging.DebugLevel }
			// Only the pins that diagnose Subscribe, Root delivery and fill. MsgPin would be too chatty.
			cfg.Logger.Pins = node.FillPin | node.ConnPin | node.MsgReceivePin
		},
		// These callbacks make replication visible in the logs. Fill breaks log at Warn, or fill
		// failures are silent.
		OnRootReceived: func(c *node.Conn, r *registry.Root) error {
			a.log.WithField("visor", cipher.PubKey(r.Pub)).WithField("seq", r.Nonce).
				Debug("CXO aggregator: root received")
			// The visor's inbound conn closes soon after the Root, so dial a TPD-owned conn to give
			// later Roots a stable source to fill from.
			a.ensureConn(r.Pub)
			// Fetch just the small tp-list path now, as a busy visor's full fill never finishes on this
			// conn. It is detached so it cannot stall the node's event loop.
			a.reconcileTargeted(c, r)
			return nil
		},
		OnRootFilled: func(r *registry.Root) {
			a.log.WithField("visor", cipher.PubKey(r.Pub)).WithField("seq", r.Nonce).
				Debug("CXO aggregator: root filled")
			a.handleRootFilled(r)
		},
		OnFillingBreaks: func(r *registry.Root, reason error) {
			a.log.WithError(reason).WithField("visor", cipher.PubKey(r.Pub)).WithField("seq", r.Nonce).
				Warn("CXO aggregator: root filling broke")
			// A broken fill usually still stored transports/list (see recoverTransportListOnBreak).
			a.recoverTransportListOnBreak(r)
		},
		// Drop the cached list when its feed is reclaimed, or it pins memory as visor PKs churn.
		OnFeedReclaimed: func(feed skycipher.PubKey) {
			a.mu.Lock()
			delete(a.lastList, feed)
			a.forgetRoot(cipher.PubKey(feed))
			a.mu.Unlock()
		},
	})
	if err != nil {
		return nil, err
	}
	a.core = core
	a.cxoNode = core.Node()
	return a, nil
}

// Run starts the reconcile + cleanup loops. Returns immediately; they
// run until ctx is canceled or Close is called. Idempotent.
func (a *Aggregator) Run(ctx context.Context) {
	a.runOnce.Do(func() {
		stopped := cxoaggregate.AggregatorRunning()
		a.stopRunning.Store(&stopped)
		ctx, cancel := context.WithCancel(ctx)
		flushed := make(chan struct{})
		stop := func() { cancel(); <-flushed }
		a.stopFlushing.Store(&stop)
		go func() {
			defer close(flushed)
			a.flushPaced(ctx)
		}()
		go a.runCheckpointFlush(ctx)
	})
	a.core.Run(ctx)
}

// Close writes the held reports, stops the loops and tears down the CXO node. Idempotent.
func (a *Aggregator) Close() error {
	if f := a.stopRunning.Load(); f != nil {
		(*f)()
	}
	if stop := a.stopFlushing.Load(); stop != nil {
		(*stop)()
	}
	return a.core.Close()
}

// FeedPK returns the PK visors should dial (dmsgT.ConnectPK), the TPD service PK from New's
// SecKey, held in Transport.DiscoveryDmsg.
func (a *Aggregator) FeedPK() cipher.PubKey { return a.core.FeedPK() }

// ensureConn keeps a TPD-owned CXO conn to a visor, since its inbound conns close before a
// fill completes. It is idempotent, with a per-PK guard against dial storms.
func (a *Aggregator) ensureConn(feedPK skycipher.PubKey) {
	if feedPK == (skycipher.PubKey{}) || feedPK == a.cxoNode.ID() {
		return
	}
	a.mu.Lock()
	if a.dialing == nil {
		a.dialing = make(map[skycipher.PubKey]struct{})
	}
	if _, busy := a.dialing[feedPK]; busy {
		a.mu.Unlock()
		return
	}
	a.dialing[feedPK] = struct{}{}
	a.mu.Unlock()

	go func() {
		defer func() {
			a.mu.Lock()
			delete(a.dialing, feedPK)
			a.mu.Unlock()
		}()
		var pk cipher.PubKey
		copy(pk[:], feedPK[:])
		ctx, cancel := context.WithTimeout(context.Background(), ensureConnTimeout)
		defer cancel()
		conn, err := a.cxoNode.DMSG().ConnectPK(ctx, pk)
		if err != nil {
			a.log.WithError(err).WithField("visor", cipher.PubKey(feedPK)).
				Debug("CXO aggregator: dial-back to visor failed; will retry on next Root")
			return
		}
		// Warm conn established/confirmed — subscribe on it now rather than
		// at the next reconcile tick.
		a.core.SubscribeConn(conn)
	}()
}

// handleRootFilled is the OnRootFilled callback. r.Pub, the feed's visor, is the reporter PK
// for dispatches.
func (a *Aggregator) handleRootFilled(r *registry.Root) {
	if r == nil || len(r.Refs) == 0 {
		return
	}
	// Before the repeat check: an unchanged Root still refreshes registrations.
	a.deliverRegistrations(r)
	if rep := cipher.PubKey(r.Pub); rep != (cipher.PubKey{}) && a.rootIsRepeat(rep, r, time.Now()) {
		return
	}
	// One slot per Root across decode and dispatch, as per-leaf slots let every feed hold a
	// decoded tree at once.
	defer a.acquireIngest()()
	pack, err := a.cxoNode.Container().Pack(r, treestore.Registry)
	if err != nil {
		a.log.WithError(err).Debug("CXO aggregator: get pack failed")
		return
	}
	var rootNode treestore.TreeNode
	if err := r.Refs[0].Value(pack, &rootNode); err != nil {
		a.log.WithError(err).Debug("CXO aggregator: decode root TreeNode failed")
		return
	}
	reporter := cipher.PubKey(r.Pub)
	// Drop a Root with no publisher, or bandwidth is written under the zero PubKey.
	if reporter == (cipher.PubKey{}) {
		a.log.Debug("CXO aggregator: dropping root with zero publisher PK")
		return
	}
	// If the Root has any telemetry shard, use the shards and ignore legacy current leaves, for
	// mixed fleets.
	skipCurrent := rootHasTelemetryShards(pack, &rootNode)
	a.walkAndDispatch(pack, &rootNode, "", reporter, skipCurrent)
}

// rootHasTelemetryShards reports whether "transports" has a "telemetry" branch. A partial
// fill gives false, which is safe as real shards are inline in the Root.
func rootHasTelemetryShards(pack registry.Pack, rootNode *treestore.TreeNode) bool {
	_, tsub, found := cxoaggregate.ChildByName(pack, rootNode, "transports")
	if !found || tsub == nil {
		return false
	}
	_, tel, ok := cxoaggregate.ChildByName(pack, tsub, "telemetry")
	return ok && tel != nil
}

// recoverTransportListOnBreak dispatches just the list leaf, usually stored when a fill
// breaks. It reconciles on a goroutine so the event loop does not stall.
func (a *Aggregator) recoverTransportListOnBreak(r *registry.Root) {
	if r == nil || len(r.Refs) == 0 {
		return
	}
	reporter := cipher.PubKey(r.Pub)
	if reporter == (cipher.PubKey{}) {
		return
	}
	pack, err := a.cxoNode.Container().Pack(r, treestore.Registry)
	if err != nil {
		return
	}
	var rootNode treestore.TreeNode
	if err := r.Refs[0].Value(pack, &rootNode); err != nil {
		return // root node object itself wasn't fetched before the break
	}
	// Prefer the top-level "tp-list", which a truncated fill almost always has, over legacy
	// "transports"/"list".
	leaf, dispatchPath, ok := findDiscoveryLeaf(pack, &rootNode)
	if !ok || leaf == nil {
		return
	}
	a.log.WithField("visor", reporter).WithField("path", dispatchPath).
		Debug("CXO aggregator: recovered transport list from partial fill")
	leafCopy := append([]byte(nil), leaf...)
	// This recovery only ever dispatches the tp-list discovery leaf, never a
	// current leaf, so skipCurrent is irrelevant (pass false).
	go a.dispatchLeafSlot(dispatchPath, leafCopy, reporter)
}

// reconcileTargeted fetches only the tp-list path on each Root and reconciles at once,
// detached and one per feed. Objects stay in memory, leaving the full fill undisturbed.
func (a *Aggregator) reconcileTargeted(conn *node.Conn, r *registry.Root) {
	if conn == nil || r == nil || len(r.Refs) == 0 {
		return
	}
	reporter := cipher.PubKey(r.Pub)
	// Ignore a Root with no publisher, as in handleRootFilled.
	if reporter == (cipher.PubKey{}) {
		return
	}

	// Allow one in-flight fetch per feed, so rapid republishes do not pile up goroutines.
	a.mu.Lock()
	if a.fetching == nil {
		a.fetching = make(map[skycipher.PubKey]struct{})
	}
	if _, busy := a.fetching[r.Pub]; busy {
		a.mu.Unlock()
		return
	}
	a.fetching[r.Pub] = struct{}{}
	a.mu.Unlock()

	go func() {
		defer func() {
			a.mu.Lock()
			delete(a.fetching, r.Pub)
			a.mu.Unlock()
		}()

		entries, version, ok := a.fetchDiscoveryLeaf(conn, r)
		if ok {
			// Fresh snapshot (cached by the fetch, so a later failed fetch
			// can re-apply it): reconcile.
			a.applyReconcile(entries, reporter, version)
			return
		}
		// On a failed fetch re-apply the last snapshot to beat the TTL. A visor sending no Roots is
		// not refreshed and expires normally.
		a.reapplyCached(r.Pub, reporter)
	}()
}

// fetchDiscoveryLeaf walks just the tp-list path over conn, bounded by object count and time.
// It returns the full entry set and true only if the leaf decoded cleanly.
func (a *Aggregator) fetchDiscoveryLeaf(conn *node.Conn, r *registry.Root) (entries []*transport.Entry, version string, ok bool) {
	return a.fetchDiscoveryLeafWithGetter(conn.Getter(), r)
}

// fetchDiscoveryLeafWithGetter is the core of fetchDiscoveryLeaf, split out so tests can use
// a synthetic Getter.
func (a *Aggregator) fetchDiscoveryLeafWithGetter(g skyobject.Getter, r *registry.Root) (entries []*transport.Entry, version string, ok bool) {
	reporter := cipher.PubKey(r.Pub)
	bg := newBoundedGetter(g, maxTargetedFetchObjects, targetedFetchTimeout)
	pack, err := a.cxoNode.Container().Preview(r, bg)
	if err != nil {
		a.log.WithError(err).WithField("visor", reporter).
			Debug("CXO aggregator: targeted preview pack failed")
		return nil, "", false
	}
	var rootNode treestore.TreeNode
	if err := r.Refs[0].Value(pack, &rootNode); err != nil {
		a.log.WithError(err).WithField("visor", reporter).
			Debug("CXO aggregator: targeted root node fetch failed")
		return nil, "", false
	}
	if a.hub.Active() {
		a.hub.Deliver(reporter, cxoaggregate.RegistrationLeaves(pack, &rootNode))
	}
	leaf, path, found := findDiscoveryLeaf(pack, &rootNode)
	if !found || leaf == nil {
		return nil, "", false
	}
	// Most Roots republish an unchanged list: skip the JSON decode, which was
	// ~5% of TPD CPU on prod01 (2026-09-30).
	h := fnv.New64a()
	h.Write(leaf) //nolint:errcheck,gosec
	sum := h.Sum64()
	a.mu.Lock()
	prev, had := a.lastList[r.Pub]
	a.mu.Unlock()
	if had && prev.sum == sum {
		return prev.entries, prev.version, true
	}
	leaf = cxoutils.Gunzip(leaf) // publisher may gzip; raw bodies pass through
	var list transportListLeaf
	if err := decodeTransportList(leaf, &list); err != nil {
		a.log.WithError(err).WithField("visor", reporter).WithField("path", path).
			Debug("CXO aggregator: targeted transport list decode failed")
		return nil, "", false
	}
	a.log.WithField("visor", reporter).WithField("path", path).
		Debug("CXO aggregator: targeted discovery-leaf fetch landed transport list")
	entries = list.entries(reporter)
	a.mu.Lock()
	if a.lastList != nil {
		a.lastList[r.Pub] = cachedList{entries: entries, version: list.Version, sum: sum}
	}
	a.mu.Unlock()
	return entries, list.Version, true
}

// reapplyCached keeps a reporter's last good list alive after a failed fetch. Refresh only,
// as the old list's absences must not delete anything.
func (a *Aggregator) reapplyCached(pub skycipher.PubKey, reporter cipher.PubKey) {
	a.mu.Lock()
	cached, has := a.lastList[pub]
	a.mu.Unlock()
	if has {
		a.applyRefresh(cached.entries, reporter, cached.version)
	}
}

func (a *Aggregator) applyRefresh(entries []*transport.Entry, reporter cipher.PubKey, version string) {
	defer a.acquireIngest()()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.sink.RefreshTransportsFromCXO(ctx, entries, reporter, version); err != nil {
		a.log.WithError(err).WithField("reporter", reporter).
			Debug("CXO aggregator: cached-list RefreshTransportsFromCXO failed")
	}
}

func (a *Aggregator) applyReconcile(entries []*transport.Entry, reporter cipher.PubKey, version string) {
	defer a.acquireIngest()()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.sink.ReconcileTransportsFromCXO(ctx, entries, reporter, version); err != nil {
		a.log.WithError(err).WithField("reporter", reporter).
			Debug("CXO aggregator: targeted ReconcileTransportsFromCXO failed")
	}
}

// boundedGetter caps a Getter's object count and time, so a hostile Root cannot drive
// unbounded requests. Past either, Get returns errTargetedFetchBudget.
type boundedGetter struct {
	inner    skyobject.Getter
	max      int
	deadline time.Time

	mu    sync.Mutex
	count int
}

func newBoundedGetter(inner skyobject.Getter, max int, within time.Duration) *boundedGetter {
	return &boundedGetter{inner: inner, max: max, deadline: time.Now().Add(within)}
}

// Get satisfies skyobject.Getter.
func (b *boundedGetter) Get(key skycipher.SHA256) (val []byte, err error) {
	b.mu.Lock()
	if b.count >= b.max || time.Now().After(b.deadline) {
		b.mu.Unlock()
		return nil, errTargetedFetchBudget
	}
	b.count++
	b.mu.Unlock()
	return b.inner.Get(key)
}

// findDiscoveryLeaf finds the list leaf in a possibly partial tree, "tp-list" before
// "transports"/"list". It returns the bytes and the dispatch path.
func findDiscoveryLeaf(pack registry.Pack, rootNode *treestore.TreeNode) (leaf []byte, path string, ok bool) {
	if l, _, found := cxoaggregate.ChildByName(pack, rootNode, tpdListLeafName); found && l != nil {
		return l, tpdListLeafName, true
	}
	if _, tsub, found := cxoaggregate.ChildByName(pack, rootNode, "transports"); found && tsub != nil {
		if l, _, found := cxoaggregate.ChildByName(pack, tsub, "list"); found && l != nil {
			return l, "transports/list", true
		}
	}
	return nil, "", false
}

// walkAndDispatch descends a TreeStore tree and routes known leaf paths to BandwidthSink.
// Others, like tier and service bitmaps, are not dispatched yet.
func (a *Aggregator) walkAndDispatch(pack registry.Pack, n *treestore.TreeNode, basePath string, reporter cipher.PubKey, skipCurrent bool) {
	count, err := n.Children.Len(pack)
	if err != nil {
		return
	}
	for i := range count {
		var entry treestore.TreeEntry
		if _, err := n.Children.ValueByIndex(pack, i, &entry); err != nil {
			if errors.Is(err, registry.ErrInvalidRefs) {
				break // the length is wrong, there is no further child
			}
			continue
		}
		fullPath := entry.Name
		if basePath != "" {
			fullPath = basePath + "/" + entry.Name
		}
		if len(entry.Leaf) > 0 {
			a.dispatchLeaf(fullPath, entry.Leaf, reporter, skipCurrent)
			continue
		}
		if entry.Sub.Hash != (skycipher.SHA256{}) {
			var sub treestore.TreeNode
			if err := entry.Sub.Value(pack, &sub); err == nil {
				a.walkAndDispatch(pack, &sub, fullPath, reporter, skipCurrent)
			}
		}
	}
}

// dispatchLeaf routes a leaf by path (entry, tombstone, telemetry shard, current, timeline).
// skipCurrent ignores legacy current leaves so shards are not double-applied.
func (a *Aggregator) dispatchLeaf(path string, leaf []byte, reporter cipher.PubKey, skipCurrent bool) {
	// A sharded telemetry leaf packs many transports, each applied like a legacy current one.
	if _, ok := parseTelemetryShardPath(path); ok {
		a.dispatchTelemetryShard(path, leaf, reporter)
		return
	}
	if _, ok := telemetrywire.ParseCheckpointLeafPath(path); ok {
		a.dispatchCheckpoints(path, leaf, reporter)
		return
	}
	// Gunzip passes raw bodies through, so visors may switch to gzip. Deploy this reader before
	// they do.
	leaf = cxoutils.Gunzip(leaf)
	// tp-list (or legacy transports/list) is the full set, so register new and deregister
	// absent ones.
	if path == tpdListLeafName || path == "transports/list" {
		var list transportListLeaf
		if err := decodeTransportList(leaf, &list); err != nil {
			a.log.WithError(err).WithField("path", path).Debug("CXO aggregator: transport list leaf decode failed")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.sink.ReconcileTransportsFromCXO(ctx, list.entries(reporter), reporter, list.Version); err != nil {
			a.log.WithError(err).WithField("reporter", reporter).Debug("CXO aggregator: ReconcileTransportsFromCXO failed")
		}
		return
	}
	if tpID, date, ok := parseTransportTimelinePath(path); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if a.foreign(ctx, reporter, tpID)[tpID] {
			return
		}
		if err := a.sink.IngestTransportTimeline(ctx, tpID, date, leaf); err != nil {
			a.log.WithError(err).WithField("transport", tpID).WithField("date", date).
				Debug("CXO aggregator: IngestTransportTimeline failed")
		}
		return
	}
	if tpID, ok := parseTransportEntryPath(path); ok {
		var leafEntry transportEntryLeaf
		if err := json.Unmarshal(leaf, &leafEntry); err != nil {
			a.log.WithError(err).WithField("path", path).Debug("CXO aggregator: entry leaf decode failed")
			return
		}
		// The leaf's entry ID must match the path's UUID, else it is a publisher bug or tampering.
		if leafEntry.Entry == nil || leafEntry.Entry.ID != tpID {
			a.log.WithField("path", path).Debug("CXO aggregator: entry leaf id mismatch")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.sink.RegisterTransportFromCXO(ctx, leafEntry.Entry, reporter, leafEntry.Version); err != nil {
			a.log.WithError(err).WithField("transport", tpID).
				Debug("CXO aggregator: RegisterTransportFromCXO failed")
		}
		return
	}
	if tpID, ok := parseTransportTombstonePath(path); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.sink.DeregisterTransportFromCXO(ctx, tpID, reporter); err != nil {
			a.log.WithError(err).WithField("transport", tpID).
				Debug("CXO aggregator: DeregisterTransportFromCXO failed")
		}
		return
	}
	id, ok := parseCurrentTransportPath(path)
	if !ok {
		return
	}
	// This Root also carries sharded telemetry (upgraded visor); the
	// shards are authoritative, so ignore any lingering legacy current leaf.
	if skipCurrent {
		return
	}
	var snap liveSnapshot
	if err := json.Unmarshal(leaf, &snap); err != nil {
		a.log.WithError(err).WithField("path", path).Debug("CXO aggregator: live snapshot decode failed")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if a.foreign(ctx, reporter, id)[id] {
		return
	}
	a.applyTelemetry(ctx, id, reporter, snap.SentBytes, snap.RecvBytes, snap.ThroughputBps,
		snap.LatencyMinMS, snap.LatencyMaxMS, snap.LatencyAvgMS, snap.Type, snap.SampledAt)
}

// dispatchTelemetryShard decodes a shard leaf and applies every row. A bad blob is dropped
// whole, not partly applied.
func (a *Aggregator) dispatchTelemetryShard(path string, leaf []byte, reporter cipher.PubKey) {
	shard, entries, err := telemetrywire.DecodeShard(leaf)
	if err != nil {
		a.log.WithError(err).WithField("path", path).Debug("CXO aggregator: telemetry shard decode failed")
		return
	}
	now := time.Now().UTC()
	sum := sha256.Sum256(leaf)
	unchanged := a.tel.unchanged(reporter, shard, sum, now)
	ctx, cancel := context.WithTimeout(context.Background(), telemetryShardTimeout)
	defer cancel()
	var (
		due   []heldSnap
		beats []beatItem
	)
	ids := make([]uuid.UUID, len(entries))
	for i := range entries {
		ids[i] = entries[i].ID
	}
	foreign := a.foreign(ctx, reporter, ids...)
	for i := range entries {
		if ctx.Err() != nil {
			// Every remaining write would fail at once; say so once.
			a.log.WithField("path", path).WithField("skipped", len(entries)-i).
				Debug("CXO aggregator: telemetry shard ran out of time")
			return
		}
		e := &entries[i]
		// Belt-and-suspenders: a row whose ID doesn't belong to this shard
		// signals a malformed/spoofed blob — skip it rather than mis-apply.
		if telemetrywire.ShardOf(e.ID) != shard || foreign[e.ID] {
			continue
		}
		tpType := telemetrywire.CodeToType(e.Type)
		if a.beatWanted(e.ID, tpType, now) {
			// A changed row is dated by its sample time; an unchanged one by
			// now, since the Root only proves the transport is up now.
			at := now
			if !unchanged && e.SampledAtUnix > 0 {
				at = sampleTime(time.Unix(int64(e.SampledAtUnix), 0), now)
			}
			beats = append(beats, beatItem{id: e.ID, tpType: tpType, at: at})
		}
		if unchanged {
			continue // already applied; the Root only proves the transport is up now
		}
		k := telKey{id: e.ID, reporter: reporter}
		snap := telSnap{sent: e.SentBytes, recv: e.RecvBytes, throughput: float64(e.ThroughputBps),
			latMin: float64(e.LatMin), latMax: float64(e.LatMax), latAvg: float64(e.LatAvg), tp: tpCodeOf(tpType), sameNet: telemetrywire.SameNetwork(e.Type), at: now.UnixNano()}
		for _, s := range a.pace.offer(k, snap, now) {
			due = append(due, heldSnap{k: k, s: s})
		}
	}
	// One batch each for the shard's due snapshots and heartbeats.
	a.applyDue(ctx, due)
	a.recordBeats(ctx, beats)
	if !unchanged {
		a.tel.applied(reporter, shard, sum, now)
	}
}

// applyTelemetry applies bandwidth, throughput, latency and heartbeat for one transport,
// for both sharded and legacy leaves.
func (a *Aggregator) applyTelemetry(ctx context.Context, id uuid.UUID, reporter cipher.PubKey,
	sent, recv uint64, throughputBps, latMin, latMax, latAvg float64, tpType string, at time.Time) {
	// The uptime heartbeat is paced on its own (telemetry_dedup.go).
	a.heartbeat(ctx, id, tpType, at)
	k := telKey{id: id, reporter: reporter}
	s := telSnap{sent: sent, recv: recv, throughput: throughputBps,
		latMin: latMin, latMax: latMax, latAvg: latAvg, tp: tpCodeOf(tpType)}
	for _, s := range a.pace.offer(k, s, time.Now()) {
		a.applySnap(ctx, k, s)
	}
}

// applySnap writes one telemetry snapshot to the store.
func (a *Aggregator) applySnap(ctx context.Context, k telKey, s telSnap) {
	id, reporter := k.id, k.reporter
	sent, recv, throughputBps, tpType := s.sent, s.recv, s.throughput, s.tpType()
	latMin, latMax, latAvg := s.latMin, s.latMax, s.latAvg
	if err := a.sink.UpdateBandwidth(ctx, id.String(), reporter, sent, recv, tpType); err != nil {
		a.log.WithError(err).WithField("transport", id).Debug("CXO aggregator: UpdateBandwidth failed")
	}
	if throughputBps > 0 {
		if err := a.sink.UpdateThroughput(ctx, id.String(), reporter, throughputBps); err != nil {
			a.log.WithError(err).WithField("transport", id).Debug("CXO aggregator: UpdateThroughput failed")
		}
	}
	// The store is last-writer-wins, so require all three latencies > 0, or an edge whose probe
	// never completed clobbers the other edge's record.
	if latMin > 0 && latMax > 0 && latAvg > 0 {
		if err := a.sink.UpdateLatency(ctx, id.String(), latMin, latMax, latAvg, tpType); err != nil {
			a.log.WithError(err).WithField("transport", id).Debug("CXO aggregator: UpdateLatency failed")
		}
	}
}

// sampleTime is when a visor says it took a sample, or now when its clock cannot be
// right: over one timeline slot ahead, or over a day behind.
func sampleTime(at, now time.Time) time.Time {
	if at.After(now.Add(5*time.Minute)) || now.Sub(at) > 24*time.Hour {
		return now
	}
	return at.UTC()
}

// edgeSource is a sink that knows the edges of transports.
type edgeSource interface {
	TransportEdges(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][2]cipher.PubKey, error)
}

// foreign returns which of ids are transports of other visors, whose reports about
// them do not count. A transport nobody registered yet is not one.
func (a *Aggregator) foreign(ctx context.Context, reporter cipher.PubKey, ids ...uuid.UUID) map[uuid.UUID]bool {
	src, ok := a.sink.(edgeSource)
	if !ok || len(ids) == 0 {
		return nil
	}
	pairs, err := src.TransportEdges(ctx, ids)
	if err != nil {
		a.log.WithError(err).Debug("CXO aggregator: some transport edges could not be read")
	}
	var out map[uuid.UUID]bool
	for id, e := range pairs {
		if e[0] == reporter || e[1] == reporter {
			continue
		}
		if out == nil {
			out = make(map[uuid.UUID]bool)
		}
		out[id] = true
	}
	if len(out) > 0 {
		a.log.WithField("reporter", reporter).WithField("transports", len(out)).
			Debug("CXO aggregator: left out reports about transports of other visors")
	}
	return out
}

// heartbeat records uptime at most once per heartbeatEvery across both edges (see
// telemetry_dedup.go). at is when the transport was seen up, and zero means now.
func (a *Aggregator) heartbeat(ctx context.Context, id uuid.UUID, tpType string, at time.Time) {
	if tpType == "" {
		return
	}
	now := time.Now().UTC()
	at = sampleTime(at, now)
	if !a.tel.beatDue(id, now) {
		return
	}
	if err := a.sink.RecordTransportHeartbeat(ctx, id, tpType, at); err != nil {
		a.log.WithError(err).WithField("transport", id).Debug("CXO aggregator: RecordTransportHeartbeat failed")
	}
}

// parseTelemetryShardPath returns the shard of "transports/telemetry/<sh>" (2-hex 00..0f),
// mirroring telemetrywire.LeafPath.
func parseTelemetryShardPath(path string) (uint8, bool) {
	const prefix = "transports/telemetry/"
	if !strings.HasPrefix(path, prefix) {
		return 0, false
	}
	rest := path[len(prefix):]
	if len(rest) != 2 {
		return 0, false
	}
	var sh uint8
	for i := range 2 {
		c := rest[i]
		var d uint8
		switch {
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		default:
			return 0, false
		}
		sh = sh<<4 | d
	}
	if sh >= telemetrywire.ShardCount {
		return 0, false
	}
	return sh, true
}

// parseTransportTimelinePath returns the UUID and date of
// "transports/<uuid>/<YYYY-MM-DD>/timeline", or false.
func parseTransportTimelinePath(path string) (uuid.UUID, string, bool) {
	const prefix = "transports/"
	const suffix = "/timeline"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return uuid.UUID{}, "", false
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	parts := strings.Split(mid, "/")
	if len(parts) != 2 {
		return uuid.UUID{}, "", false
	}
	id, err := uuid.Parse(parts[0])
	if err != nil {
		return uuid.UUID{}, "", false
	}
	date := parts[1]
	if len(date) != len("2006-01-02") || date[4] != '-' || date[7] != '-' {
		return uuid.UUID{}, "", false
	}
	for i, c := range date {
		if i == 4 || i == 7 {
			continue
		}
		if c < '0' || c > '9' {
			return uuid.UUID{}, "", false
		}
	}
	return id, date, true
}

// parseCurrentTransportPath returns the transport UUID for paths
// shaped "transports/<uuid>/current", or false otherwise.
func parseCurrentTransportPath(path string) (uuid.UUID, bool) {
	return parseTransportLeafByName(path, "/current")
}

// parseTransportEntryPath returns the transport UUID for paths shaped
// "transports/<uuid>/entry", or false otherwise.
func parseTransportEntryPath(path string) (uuid.UUID, bool) {
	return parseTransportLeafByName(path, "/entry")
}

// parseTransportTombstonePath returns the transport UUID for paths
// shaped "transports/<uuid>/tombstone", or false otherwise.
func parseTransportTombstonePath(path string) (uuid.UUID, bool) {
	return parseTransportLeafByName(path, "/tombstone")
}

// parseTransportLeafByName extracts the transport UUID from any path
// shaped "transports/<uuid><suffix>" with no extra slashes between.
func parseTransportLeafByName(path, suffix string) (uuid.UUID, bool) {
	const prefix = "transports/"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return uuid.UUID{}, false
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	if strings.Contains(mid, "/") {
		return uuid.UUID{}, false
	}
	id, err := uuid.Parse(mid)
	if err != nil {
		return uuid.UUID{}, false
	}
	return id, true
}

// Ingest applies a Root the host published itself, on the node it lent this
// aggregator (see cxoaggregate.Core.Ingest).
func (a *Aggregator) Ingest(r *registry.Root) { a.core.Ingest(r) }

// Stats reports the aggregator's current state.
func (a *Aggregator) Stats() cxoaggregate.Stats {
	s := a.core.Stats()
	if a.hub.Active() || a.hub.Delivered() > 0 {
		s.Consumers, s.Delivered = cxoaggregate.FeedConsumerServices(), a.hub.Delivered()
	}
	return s
}

// deliverRegistrations hands the registration leaves of a Root in the store
// to the services registered in this process.
func (a *Aggregator) deliverRegistrations(r *registry.Root) {
	reporter := cipher.PubKey(r.Pub)
	if !a.hub.Active() || reporter.Null() {
		return
	}
	pack, err := a.cxoNode.Container().Pack(r, treestore.Registry)
	if err != nil {
		return
	}
	var rootNode treestore.TreeNode
	if err := r.Refs[0].Value(pack, &rootNode); err != nil {
		return
	}
	a.hub.Deliver(reporter, cxoaggregate.RegistrationLeaves(pack, &rootNode))
}

// noChangeFullEvery is how often an unchanged feed is still fully applied, within the
// 5-minute registration TTL and 90s heartbeat cadence (telemetry_dedup.go).
const noChangeFullEvery = 90 * time.Second

// appliedRoot is the tree hash of a reporter's last Root applied in full.
type appliedRoot struct {
	tree skycipher.SHA256
	at   time.Time
}

// rootIsRepeat reports whether r has the same tree as the last full apply, less than
// noChangeFullEvery ago. Visors republish every 45s even if unchanged.
func (a *Aggregator) rootIsRepeat(reporter cipher.PubKey, r *registry.Root, now time.Time) bool {
	tree := r.Refs[0].Hash
	a.rootsMu.Lock()
	defer a.rootsMu.Unlock()
	if a.roots == nil {
		a.roots = make(map[cipher.PubKey]appliedRoot)
	}
	if last, ok := a.roots[reporter]; ok && last.tree == tree && now.Sub(last.at) < noChangeFullEvery {
		return true
	}
	a.roots[reporter] = appliedRoot{tree: tree, at: now}
	return false
}

// forgetRoot drops a reporter's applied-Root record, when its feed is
// reclaimed.
func (a *Aggregator) forgetRoot(reporter cipher.PubKey) {
	a.rootsMu.Lock()
	delete(a.roots, reporter)
	a.rootsMu.Unlock()
}
