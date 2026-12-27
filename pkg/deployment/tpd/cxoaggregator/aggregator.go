// Package cxoaggregator pkg/deployment/tpd/cxoaggregator/aggregator.go c3-net-discovery
// that subscribes to per-visor TreeStore feeds and mirrors received
// telemetry into the TPD's redis store.
//
// Architecture: visors dial TPD's CXO listener (the visor knows
// TPD's PK from Transport.DiscoveryDmsg) and the inbound conns drive
// subscription. The aggregator does NOT enumerate visors and dial
// out — that approach has trouble with reconnection (no clean signal
// when a remote node restarts) and requires plumbing the full visor
// list. Reverse-dial:
//
//   - Visor brings up its publisher and periodically calls
//     pub.AnnounceTo(tpdPK), which dials this aggregator's CXO node
//     over DMSG. ConnectPK is idempotent — alive conn = no-op,
//     dropped conn = redial.
//   - Aggregator's reconcile loop walks Node.Connections(), and for
//     each conn it isn't already subscribed to as a feed (where the
//     feed PK == the conn's remote PK), calls conn.Subscribe.
//   - When CXO finishes filling a Root from a subscribed feed,
//     OnRootFilled fires; the aggregator walks the TreeStore tree,
//     parses leaves, dispatches transports/<uuid>/current updates
//     to BandwidthSink.
//
// Visor restart is handled implicitly: visor reconnects to DMSG,
// re-dials TPD, the new conn arrives at TPD, next reconcile
// subscribes again. No staleness detection needed on TPD's side.
//
// One CXO Node serves all subscriptions; visors with many feeds (or
// future TPD-side re-publishing) share storage and goroutines
// instead of paying a per-visor node cost.
//
// The node itself, the service-identity binding, the connect-driven
// reconcile/subscribe loop, the grace-gated orphan-feed reclaim and the
// cleanup sweep live in pkg/cxo/cxoaggregate, shared with the
// dmsg-discovery and AR aggregators. Everything below is TPD-specific:
// the targeted discovery-leaf fetch, the dial-back that keeps a fill
// source alive, the partial-fill transport-list recovery, and the whole
// leaf-path dispatch table.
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

// Sink receives per-transport updates from visor TreeStore feeds. The
// telemetry methods (UpdateBandwidth / UpdateLatency /
// RecordTransportHeartbeat / IngestTransportTimeline) are satisfied
// by the TPD's redis store directly. The metadata methods
// (RegisterTransportFromCXO / DeregisterTransportFromCXO) require
// the redis write plus the API-layer DHT mirror update; the wiring
// in cmd/svc/transport-discovery/commands/root.go composes a sink
// adapter that delegates each method to the appropriate place.
type Sink interface {
	UpdateBandwidth(ctx context.Context, transportID string, reporterPK cipher.PubKey, sent, recv uint64, tpType string) error
	UpdateLatency(ctx context.Context, transportID string, minMS, maxMS, avgMS float64, tpType string) error
	// UpdateThroughput records a transport's passively-observed PEAK
	// goodput estimate (bytes/sec), carried on the sharded telemetry feed
	// alongside the cumulative sent/recv counters. It is a real capacity
	// metric NOT derivable from those counters (average-over-interval vs
	// tracked peak). Recorded per-transport, last-writer-wins with a
	// peak-preserving max.
	UpdateThroughput(ctx context.Context, transportID string, reporterPK cipher.PubKey, bps float64) error
	// at is the visor-side observation time (snap.SampledAt), so a
	// heartbeat that crosses a 5-minute slot boundary in transit
	// still credits the slot the visor was actually online for.
	RecordTransportHeartbeat(ctx context.Context, tpID uuid.UUID, tpType string, at time.Time) error
	// IngestTransportTimeline OR-merges a visor-supplied 36-byte
	// per-transport uptime bitmap into the persistent timeline for
	// (tpID, date). Used by dispatchLeaf to absorb the
	// transports/<id>/<date>/timeline leaves.
	IngestTransportTimeline(ctx context.Context, tpID uuid.UUID, date string, bitmap []byte) error
	// RegisterTransportFromCXO accepts a transport entry published on
	// a visor's TreeStore feed under transports/<uuid>/entry. The
	// implementation MUST verify reporter is an edge of the entry
	// (auth equivalence to the SW-Sig httpauth used by the HTTP
	// register endpoints). version is the publishing visor's build
	// version (formerly carried in the SW-Visor-Version header).
	RegisterTransportFromCXO(ctx context.Context, entry *transport.Entry, reporter cipher.PubKey, version string) error
	// DeregisterTransportFromCXO accepts a delete signal published on
	// a visor's TreeStore feed under transports/<uuid>/tombstone. The
	// implementation MUST verify reporter is an edge of the existing
	// entry; an unknown ID is treated as a no-op (idempotent) so a
	// tombstone that arrives after a TPD-side eviction doesn't error.
	DeregisterTransportFromCXO(ctx context.Context, id uuid.UUID, reporter cipher.PubKey) error
	// ReconcileTransportsFromCXO applies the visor's full transport list
	// published as a single snapshot leaf at transports/list: it
	// registers every entry the reporter is an edge of AND deregisters
	// any of the reporter's existing transports that are ABSENT from the
	// list (absence = deletion). This is the declarative replacement for
	// the per-transport entry/tombstone leaves — self-healing, since a
	// missed update is corrected by the next snapshot.
	ReconcileTransportsFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string) error
	// RefreshTransportsFromCXO registers and refreshes the listed entries but
	// deletes nothing: for re-applying a reporter's CACHED list after a failed
	// fetch, whose absences only mean "created since".
	RefreshTransportsFromCXO(ctx context.Context, entries []*transport.Entry, reporter cipher.PubKey, version string) error
}

// BandwidthSink is retained as an alias for callers that only need the
// bandwidth half of the contract.
//
// Deprecated: use Sink. Kept so external embedders that implemented
// BandwidthSink keep compiling until they migrate.
type BandwidthSink = Sink

// liveSnapshot mirrors pkg/visor/stats.LiveSnapshot — the LEGACY,
// per-transport JSON telemetry leaf published at
// transports/<uuid>/current by visors that predate the sharded wire
// format. It is kept as a FALLBACK: a mixed fleet has both upgraded
// visors (publishing the compact sharded telemetry — see
// pkg/telemetrywire, dispatched via parseTelemetryShardPath below) and
// not-yet-upgraded visors (still publishing these current leaves). TPD
// reads whichever a given visor's Root carries; when a Root has
// transports/telemetry/* shards it uses those and IGNORES the current
// leaves (see handleRootFilled's shard-preference). Re-declared here to
// keep the dependency direction one-way: visor → spec → wire format →
// TPD-side parser. Field renames must be reflected in both places.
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

// transportEntryLeaf is the wire shape for transports/<uuid>/entry
// leaves. Carries the bare transport.Entry plus the publishing
// visor's build version (parity with the SW-Visor-Version header
// used on POST /v3/transports/). Re-declared on both sides to keep
// the dependency direction one-way; the visor publisher in
// pkg/transport/manager.go publishes the same JSON shape.
type transportEntryLeaf struct {
	Version string           `json:"version,omitempty"`
	Entry   *transport.Entry `json:"entry"`
}

// transportListLeaf is the wire shape for the transports/list snapshot
// leaf: the visor's full current transport set plus its build version.
// Re-declared here (one-way dependency); the visor publisher in
// pkg/transport/manager.go (publishTPDList) publishes the same JSON.
type transportListLeaf struct {
	Version string             `json:"version,omitempty"`
	Entries []*transport.Entry `json:"entries,omitempty"` // legacy full form (pre-compact visors)
	// Compact is the space-optimized form: each row is the remote edge +
	// type only (the reporter's own PK and the derivable transport ID are
	// dropped — ~62% smaller). Reconstructed to full entries via
	// transport.EntryFromCompact(reporter, ce). Visors on develop publish
	// this; older visors still publish Entries, which are read as-is.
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

// entries returns the reconstructed full-entry set from whichever form
// the publisher sent: the compact rows (reconstructed against reporter)
// when present, else the legacy full Entries.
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

// tombstoneLeaf is the wire shape for transports/<uuid>/tombstone
// leaves. The timestamp is informational (the visor's local
// deletion time); TPD applies the deletion at receive time and does
// not use the timestamp for ordering.
type tombstoneLeaf struct {
	DeletedAt time.Time `json:"deleted_at"`
}

// Config configures the Aggregator.
//
// TPD's service SecKey is deliberately NOT here — it is a required
// argument to New. As an optional field it was left unset on the sibling
// dmsg-discovery aggregator, node.NewNode minted a random keypair, and
// every gated visor refused the subscribe (#4569); TPD's own variant of
// that was #4168.
type Config struct {
	// ReconcileInterval is how often the aggregator re-scans the
	// CXO node's connection list and ensures each is subscribed to
	// the remote PK's feed. Defaults to 30s — small enough that a
	// fresh visor conn doesn't wait too long to see updates flow.
	ReconcileInterval time.Duration
	// CleanupInterval is how often the aggregator prunes superseded
	// Roots (keeping only the latest per feed) and sweeps the freed
	// objects from its CXO store. Without this the in-memory store
	// accumulates every Root every visor ever published — the store
	// is ephemeral (redis is authoritative), so only the newest Root
	// per feed matters. Defaults to 2m. Mirrors the treestore
	// Publisher's runCleanup, which the aggregator's node lacked.
	CleanupInterval time.Duration
	// MaxFillingTime is the per-fill STALL cap: the max time a Root fill may
	// go WITHOUT fetching an object before the CXO node aborts it with
	// ErrTimeout. The node re-arms this on every fetched object, so a large
	// hub Root that keeps making progress is never aborted — only a peer that
	// has genuinely gone quiet mid-fill is. TPD subscribes to every visor feed
	// and any flapping peer leaves a hung fill holding its "wanted" objects in
	// the in-memory cache (which cleanDown skips, so LRU can't evict them), so
	// a tight stall cap releases a dead peer's objects in seconds. The earlier
	// flat TOTAL cap did the same for dead peers but ALSO killed big-but-slow
	// live Roots at the wall clock — the residual TPD churn where a large
	// single-source feed's Root never landed inside 90s. Splitting into a
	// stall cap (this) + a hard ceiling (MaxTotalFillTime) fixes that without
	// re-opening the leak. Best-effort (an aborted fill retries on republish).
	// Defaults to 90s.
	MaxFillingTime time.Duration
	// MaxTotalFillTime is the hard ceiling on one Root's total fill time,
	// independent of progress — the backstop that keeps the progress-reset
	// MaxFillingTime stall cap from letting a peer that dribbles one object
	// per stall window pin "wanted" objects indefinitely. Must exceed
	// MaxFillingTime. Defaults to 5m.
	MaxTotalFillTime time.Duration
	// Logger overrides the default tagged logger.
	Logger *logging.Logger
	// InMemoryDB / DataDir control the aggregator's CXO storage.
	// Default is in-memory (subscribed object cache only — TPD's
	// authoritative store is redis, the CXO cache exists just to
	// satisfy CXO's filling protocol).
	InMemoryDB bool
	DataDir    string
	// Node, when set, is the host's CXO node on this port to attach to
	// (see cxoaggregate.Options.Node).
	Node *node.Node
	// DmsgPort is the DMSG port this aggregator's CXO node listens on
	// (and dials visors back on). Zero falls back to
	// cxotransport.DefaultCXOPort (50), the visor telemetry feed. TPD
	// runs a SECOND aggregator on skyenv.DmsgVisorTPListCXOPort (69) for
	// the visors' dedicated tp-list discovery feed, which fills fully
	// because its Root is tiny — the two feeds MUST be on separate nodes
	// (hence separate ports) so the same visor PK doesn't deliver two
	// different Roots to one node and flap its head.
	DmsgPort uint16
	// TelemetryApplyEvery is how often one edge's report of one transport is
	// applied to the store (see telemetry_pace.go). Zero means 15 min. It can
	// be changed later with SetTelemetryApplyEvery.
	TelemetryApplyEvery time.Duration
}

// Aggregator is the CXO subscriber side of the visor-stats data path.
// It owns one CXO Node listening on DMSG; visors dial in, subscribe
// happens per-conn during reconcile, and OnRootFilled walks the
// TreeStore tree to feed BandwidthSink.
type Aggregator struct {
	// core is the shared lifecycle: the CXO node (bound to TPD's service
	// identity), the reconcile/subscribe loop, orphan-feed reclaim and
	// cleanup. See pkg/cxo/cxoaggregate.
	core *cxoaggregate.Core
	// cxoNode is core.Node(), cached because the TPD-specific paths below
	// touch it constantly (and so the leaf-dispatch tests can drive an
	// Aggregator against a bare in-memory node without a dmsg client).
	cxoNode *node.Node
	sink    Sink
	log     *logging.Logger

	mu sync.Mutex

	// dialing guards in-flight dial-backs so the heartbeat cadence can't
	// storm ConnectPK for the same visor. Keyed by feed PK. Guarded by mu.
	dialing map[skycipher.PubKey]struct{}

	// fetching coalesces in-flight targeted discovery-leaf fetches so a
	// visor that republishes rapidly can't spawn a pile of concurrent
	// per-object request goroutines for the same feed. Keyed by feed PK.
	// Guarded by mu.
	fetching map[skycipher.PubKey]struct{}

	// lastList caches the most-recent successfully decoded transport-list
	// snapshot per reporter PK. A transient targeted-fetch failure (the
	// delivering conn closed before the handful of tp-list objects
	// arrived) re-applies the last good full set on the next Root, holding
	// the reporter's transports against the redis TTL until a fresh fetch
	// lands. Dropped when the feed is reclaimed (reclaimOrphanFeeds).
	// Guarded by mu.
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

	// roots holds, per reporter, the tree hash of the last Root applied in
	// full and when, so a Root that repeats it is not re-applied (see
	// rootIsRepeat). Guarded by rootsMu; zero value usable.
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

// maxConcurrentIngest caps concurrent leaf dispatches and list reconciles.
// Visors publish telemetry on a shared beat, so hundreds of filled Roots
// arrive together; unbounded, each ran its rows serially against redis at
// once, drained the pool, and every write timed out. Waiting here holds the
// feed's fill goroutine, which is the backpressure we want.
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

// tpdListLeafName is the current top-level CXO leaf path for a visor's
// transport-list discovery snapshot (mirrors tpdListPath in
// pkg/transport/manager.go). It is a direct child of the feed Root so its
// inline bytes land in the Root's first child-index page — reachable in a
// truncated partial fill, unlike the legacy "transports/list" which sorted
// last among the "transports" node's per-uuid children.
const tpdListLeafName = "tp-list"

// maxTargetedFetchObjects caps how many objects the targeted
// discovery-leaf fetch (reconcileTargeted) will request from a visor for
// one Root. The tp-list path is the registry + root TreeNode + the small
// top-level Children index page(s) + the tp-list TreeEntry — a handful of
// objects. The cap bounds a malicious or oversized Root so a crafted deep
// top-level index can't drive unbounded per-object requests to the peer.
const maxTargetedFetchObjects = 64

// targetedFetchTimeout bounds the whole targeted discovery-leaf fetch
// (all per-object requests for one Root together). Each underlying object
// request is separately bounded by the conn's ResponseTimeout; this is
// the ceiling on the sequential walk so a slow-drip peer can't pin the
// fetch goroutine.
const targetedFetchTimeout = 30 * time.Second

// errTargetedFetchBudget is returned by boundedGetter once the object
// count or wall-clock budget for a targeted fetch is exhausted. It
// unwinds the treestore walk cleanly (cxoaggregate.ChildByName treats an unreadable
// child as absent) rather than hanging.
var errTargetedFetchBudget = errors.New("cxoaggregator: targeted discovery fetch budget exceeded")

// New constructs an Aggregator on top of the shared cxoaggregate core,
// and wires the TPD-specific Root-lifecycle handling: the targeted
// discovery-leaf fetch and dial-back on receive, the TreeStore walk on
// fill, and the partial-fill transport-list recovery on break.
//
// sk is TPD's service secret key. It binds the CXO node identity so the
// aggregator's handshake PK is the TPD PK gated visors allowlist (they
// hold it in transport.discovery_dmsg); without it every gated visor
// rejects the subscribe and TPD never fills that visor's transports.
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
		// Override the 10m node default: cap hung fills from flapping
		// peers so their "wanted" objects are released in seconds, not
		// minutes. See the Config.MaxFillingTime doc for why this is the
		// aggregator's residual memory leak.
		MaxFillingTime:   conf.MaxFillingTime,
		MaxTotalFillTime: conf.MaxTotalFillTime,
		Logger:           conf.Logger,
		LogTag:           "CXO aggregator",
		InMemoryDB:       conf.InMemoryDB,
		DataDir:          conf.DataDir,
		Node:             conf.Node,
		NodeConfig: func(cfg *node.Config) {
			// Wire the cxo node's internal logger so its FillPin /
			// MsgReceivePin / connection-handshake debug output goes to
			// stderr (where docker logs reads it). Without this, cxo's
			// "[fill] ..." and "[%s] handleSub %s" lines are silent
			// regardless of tpd's --loglvl, and a fill failure / handshake
			// mismatch is invisible. Debug is gated on the global logger
			// level so prod runs at INFO get nothing extra.
			cfg.Logger.Output = os.Stderr
			cfg.Logger.Prefix = "[tpd-cxo-aggregator:node] "
			// Asked per line, so a log level changed at runtime takes
			// effect without rebuilding the node.
			cfg.Logger.DebugIf = func() bool { return logging.GetLevel() >= logging.DebugLevel }
			// Filter to the pins that diagnose Subscribe → Root
			// delivery → fill chains. ConnPin is loud-on-startup but
			// only one-shot; MsgPin would be too chatty (every Root +
			// every chunk request), so include only MsgReceivePin
			// which captures the publisher side of subscribe/root
			// receipt.
			cfg.Logger.Pins = node.FillPin | node.ConnPin | node.MsgReceivePin
		},
		// The three Root-lifecycle callbacks together make the CXO
		// replication chain observable from tpd's logs:
		//
		//   - OnRootReceived: a Root payload arrived from the visor's
		//     publisher. Logged at Debug. Lets us tell "Subscribe but no
		//     data" (no OnRootReceived ever) from "data arrives but can't
		//     be processed" (OnRootReceived fires but OnRootFilled
		//     doesn't).
		//   - OnRootFilled: the Root and ALL its referenced objects have
		//     been replicated successfully — the aggregator can now walk
		//     the tree. This is the main dispatch trigger.
		//   - OnFillingBreaks: replication of a Root's referenced objects
		//     failed (timeout, peer drop, missing object). Logged at Warn
		//     so it surfaces at the default log level — without this, fill
		//     failures are silent.
		OnRootReceived: func(c *node.Conn, r *registry.Root) error {
			a.log.WithField("visor", cipher.PubKey(r.Pub)).WithField("seq", r.Nonce).
				Debug("CXO aggregator: root received")
			// The inbound conn the visor AnnounceTo'd us on closes moments
			// after delivering this Root, so the immediate fill of its
			// referenced objects hits "no connections to fill from".
			// Establish a TPD-OWNED outbound conn to the visor — we hold
			// it, so subsequent Roots (the publisher re-announces on a
			// heartbeat) have a stable source to fill from.
			a.ensureConn(r.Pub)
			// Discovery decoupled from the whole-Root telemetry fill: pull
			// JUST the small tp-list leaf path off this Root now, over the
			// delivering conn, independent of the 90s MaxFillingTime fill
			// of the bulky per-transport telemetry subtree (which for a
			// busy visor never completes in the conn's window — the
			// discovery gap). The full list lands from a handful of
			// objects, so it survives the same short conn that a
			// whole-tree fill can't. Detached so its blocking per-object
			// requests can't stall the CXO node's per-head event loop
			// (this callback runs on it).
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
			// Discovery-critical recovery: a broken full-tree fill still
			// usually left transports/list in the store (see
			// recoverTransportListOnBreak).
			a.recoverTransportListOnBreak(r)
		},
		// Drop the reporter's cached transport-list snapshot when its feed
		// is reclaimed: the feed is gone (its Roots deleted), so there's
		// nothing to re-apply and the entry would otherwise pin memory as
		// visor PKs churn.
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

// FeedPK returns the aggregator's own PK — the value visors should
// dial via dmsgT.ConnectPK to put a conn on this aggregator. By
// construction it is the TPD service PK derived from the SecKey given to
// New, which is what visors hold in Transport.DiscoveryDmsg.
func (a *Aggregator) FeedPK() cipher.PubKey { return a.core.FeedPK() }

// ensureConn keeps a TPD-initiated, persistent CXO connection to a visor whose
// feed we aggregate. The aggregator otherwise ONLY accepts inbound conns (the
// visor's AnnounceTo), and those close moments after delivering a Root — so the
// fill of the Root's referenced objects finds "no connections to fill from" and
// TPD ingests almost nothing (the transport-discovery gap). A TPD-owned
// outbound conn survives (we hold it), giving every subsequent Root a stable
// source to fill from. Idempotent: ConnectPK returns the cached live conn when
// one exists; a per-PK in-flight guard prevents dial storms under the heartbeat
// cadence; unreachable visors just fail the bounded dial and are retried on the
// next Root.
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

// handleRootFilled is the OnRootFilled callback — invoked when CXO
// finishes filling a Root from a subscribed feed. r.Pub identifies
// the visor whose feed produced this Root; we use it as the
// reporter PK for any bandwidth dispatches.
func (a *Aggregator) handleRootFilled(r *registry.Root) {
	if r == nil || len(r.Refs) == 0 {
		return
	}
	// Before the repeat check: an unchanged Root still refreshes registrations.
	a.deliverRegistrations(r)
	if rep := cipher.PubKey(r.Pub); rep != (cipher.PubKey{}) && a.rootIsRepeat(rep, r, time.Now()) {
		return
	}
	// One slot per Root, held across decode and dispatch: taking it per leaf
	// let every feed decode its tree at once and wait holding it, which put
	// TPD at 3.6 GB on each telemetry beat.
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
	// A root with no publisher identity can't be attributed to a visor.
	// Dispatching it would write bandwidth under the zero PubKey — the
	// "0000…:sent" per-edge fields and the zero-PK per-visor key that became
	// the null-PK orphan transports and the ghost-attributed bandwidth in
	// /metrics. Drop it rather than mis-attribute.
	if reporter == (cipher.PubKey{}) {
		a.log.Debug("CXO aggregator: dropping root with zero publisher PK")
		return
	}
	// Prefer the compact sharded telemetry when present. An upgraded visor
	// publishes transports/telemetry/<sh> shards and NO per-transport
	// current leaves; a not-yet-upgraded visor publishes current leaves and
	// no shards. If this Root carries any shard, use the shards and ignore
	// any current leaves (mixed-fleet fallback: current is only consulted
	// when a Root has no shards at all).
	skipCurrent := rootHasTelemetryShards(pack, &rootNode)
	a.walkAndDispatch(pack, &rootNode, "", reporter, skipCurrent)
}

// rootHasTelemetryShards reports whether the Root's "transports" subtree
// contains a "telemetry" branch — the marker that this visor publishes
// the sharded wire format, so its (absent) per-transport current leaves
// should not be looked for. Tolerant of a partial fill: a missing object
// simply yields false (treat as legacy), which is safe because a visor
// that truly publishes shards will have them inline in the small Root.
func rootHasTelemetryShards(pack registry.Pack, rootNode *treestore.TreeNode) bool {
	_, tsub, found := cxoaggregate.ChildByName(pack, rootNode, "transports")
	if !found || tsub == nil {
		return false
	}
	_, tel, ok := cxoaggregate.ChildByName(pack, tsub, "telemetry")
	return ok && tel != nil
}

// recoverTransportListOnBreak is the OnFillingBreaks best-effort path.
//
// A visor's Root carries the small transports/list discovery leaf PLUS
// its bulky per-transport telemetry subtrees (transports/<uuid>/current,
// timeline, tier/service bitmaps). CXO fills the WHOLE Root before
// OnRootFilled fires, and under fleet load the delivering inbound conn
// dies mid-fill — measured live, only ~2-transport trees finish in the
// conn's window, so any visor with a real transport set (median 5, up to
// hundreds) never lands its discovery data and TPD reflected ~9% of the
// graph. But CXO fills top-down and keeps whatever objects it fetched
// (closeFiller does not roll back the store), so the small top-level
// transports/list leaf is usually already present when the fill breaks
// on a deep telemetry object. Extract and dispatch JUST that leaf so
// discovery lands even when the full telemetry fill can't complete;
// telemetry self-heals on a later fill that does finish.
//
// The redis reconcile runs on a detached goroutine so a slow store write
// can't stall the CXO node's event loop (this callback fires on it, and
// under mass breaks it fires hundreds of times per reconcile window).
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
	// Prefer the top-level "tp-list" leaf (current visors): it lives in the
	// Root's small first child-index page, so a truncated fill almost always
	// has it. Fall back to the legacy nested "transports"/"list" for visors
	// that predate the top-level move.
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

// reconcileTargeted decouples discovery from the whole-Root telemetry fill.
//
// On every OnRootReceived it does a BOUNDED, TARGETED fetch of just the
// tp-list leaf path — registry, root TreeNode, the small top-level Children
// index page(s), and the tp-list TreeEntry — over the delivering conn, and
// reconciles the reporter's full transport set immediately. This is
// INDEPENDENT of the 90s MaxFillingTime whole-Root fill and of
// OnFillingBreaks: the telemetry subtree fill can still run and fail as
// before; discovery no longer waits on it. Because the tp-list snapshot is a
// single inlined TreeEntry, landing that handful of path objects lands the
// ENTIRE transport list — where the whole-tree fill of a busy visor's
// hundreds of telemetry objects can't complete in the short-lived conn's
// window (the ~10% discovery gap this fixes).
//
// Objects are read through a Preview pack: found in the aggregator's CXO
// store if the concurrent fill already fetched them, else requested from the
// remote peer on demand and held in memory only — never written to the store,
// so this neither competes with nor disturbs the whole-Root fill or the
// cleanup sweep.
//
// Idempotent vs the OnRootFilled path: both call the declarative
// ReconcileTransportsFromCXO (register-all + deregister-absent), so if the
// whole-Root fill also later completes it simply re-applies the same set.
//
// Runs on a detached goroutine (the per-object requests block on the network)
// and is coalesced per feed so a rapidly republishing visor can't pile up
// concurrent fetches.
func (a *Aggregator) reconcileTargeted(conn *node.Conn, r *registry.Root) {
	if conn == nil || r == nil || len(r.Refs) == 0 {
		return
	}
	reporter := cipher.PubKey(r.Pub)
	// A root with no publisher identity can't be attributed to a visor —
	// same guard as handleRootFilled, so a zero-PK root never writes under
	// the null key.
	if reporter == (cipher.PubKey{}) {
		return
	}

	// Coalesce: one in-flight targeted fetch per feed. A visor that
	// republishes rapidly (or delivers the same Root on several conns)
	// otherwise spawns a goroutine + per-object request burst each time.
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
		// Fetch failed (conn closed mid-fetch, leaf absent, or budget hit):
		// re-apply the last good snapshot if we have one so the reporter's
		// transports survive the redis TTL until a later Root lands fresh.
		// Gated on receiving a Root, so a truly-gone visor (no more Roots)
		// stops being refreshed and its transports expire normally.
		a.reapplyCached(r.Pub, reporter)
	}()
}

// fetchDiscoveryLeaf builds a Preview pack over conn (remote on-demand,
// in-memory object fetch) and walks JUST the tp-list path with the same
// partial-tolerant helpers the OnFillingBreaks recovery uses. Fetching is
// bounded by object count (maxTargetedFetchObjects) and wall clock
// (targetedFetchTimeout) via boundedGetter, so a huge or hostile Root can't
// wedge the fetch. Returns the reconstructed full entry set and true iff the
// leaf was present and decoded cleanly.
func (a *Aggregator) fetchDiscoveryLeaf(conn *node.Conn, r *registry.Root) (entries []*transport.Entry, version string, ok bool) {
	return a.fetchDiscoveryLeafWithGetter(conn.Getter(), r)
}

// fetchDiscoveryLeafWithGetter is the getter-parameterized core of
// fetchDiscoveryLeaf, split out so the targeted walk/decode can be exercised
// against a synthetic Getter (no live conn) in tests.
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

// applyReconcile hands a reporter's full transport set to the sink. Shared by
// the fresh targeted fetch and the cached re-apply; the sink call is
// declarative (register-all + deregister-absent) so repeated application is a
// no-op.
// reapplyCached keeps a reporter's last good list alive after a failed fetch.
// Refresh only: the cached list predates whatever the reporter has gained
// since, so its absences must not delete anything.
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

// boundedGetter wraps a skyobject.Getter with an object-count cap and a
// wall-clock deadline. It bounds the targeted discovery-leaf fetch so a Root
// with a hostile or oversized top-level index can't drive unbounded
// per-object requests to a peer or pin the fetch goroutine. Once either bound
// is exceeded every subsequent Get returns errTargetedFetchBudget, which
// unwinds the treestore walk cleanly (cxoaggregate.ChildByName treats an unreadable child
// as absent) rather than hanging.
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

// findDiscoveryLeaf locates the transport-list snapshot leaf in a (possibly
// partially filled) Root tree, trying the current top-level "tp-list" path
// first and the legacy nested "transports"/"list" second. Returns the inline
// leaf bytes and the dispatch path to hand to dispatchLeaf.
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

// walkAndDispatch recursively descends a TreeStore tree and routes
// recognized leaf paths to BandwidthSink. Unrecognized paths are
// held in CXO's local cache and ignored — daily transport rollups,
// tier bitmaps, and service bitmaps are received but not yet
// dispatched anywhere; routing them to redis is a follow-up.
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

// dispatchLeaf is the path → action dispatcher. Recognized leaf
// shapes:
//
//	transports/<uuid>/entry               → register (metadata)
//	transports/<uuid>/tombstone           → deregister
//	transports/telemetry/<sh>             → sharded bandwidth+throughput+latency+heartbeat
//	transports/<uuid>/current             → LEGACY per-transport bandwidth+latency+heartbeat
//	transports/<uuid>/<YYYY-MM-DD>/timeline → per-transport uptime bitmap
//
// skipCurrent suppresses the legacy transports/<uuid>/current path when
// the same Root already carries transports/telemetry/* shards (an
// upgraded visor): the shards are authoritative and the current leaves,
// if any lingered, are ignored to avoid double-applying.
//
// Tier and service bitmaps still flow through the CXO cache but
// aren't yet projected into TPD's redis uptime tables.
func (a *Aggregator) dispatchLeaf(path string, leaf []byte, reporter cipher.PubKey, skipCurrent bool) {
	// Sharded telemetry (upgraded visors): one binary leaf per shard packs
	// every transport in that shard. Decode and apply each row exactly as a
	// legacy `current` snapshot is applied — bandwidth, throughput, latency,
	// and per-type uptime heartbeat.
	if _, ok := parseTelemetryShardPath(path); ok {
		a.dispatchTelemetryShard(path, leaf, reporter)
		return
	}
	if _, ok := telemetrywire.ParseCheckpointLeafPath(path); ok {
		a.dispatchCheckpoints(path, leaf, reporter)
		return
	}
	// Publishers may gzip leaf bodies (bandwidth/storage parity with the
	// HTTP path). Gunzip is self-describing — it magic-byte-detects gzip and
	// passes raw bodies through unchanged — so this reads both compressed and
	// uncompressed feeds, which is what lets a visor switch to gzip without
	// breaking a TPD that predates it (deploy this reader first).
	leaf = cxoutils.Gunzip(leaf)
	// tp-list (current) / transports/list (legacy) — the full-set snapshot
	// (declarative CRUD). Reconcile the reporter's transport set against it
	// (register new + deregister absent).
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
		// The leaf carries the entry; the path carries the UUID. They
		// must agree — a mismatch is either a publisher bug or
		// tampering and we drop it.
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

// dispatchTelemetryShard decodes one transports/telemetry/<sh> binary
// leaf and applies every packed transport row exactly as a legacy
// `current` snapshot is applied. A corrupt/truncated/wrong-version blob
// is dropped whole (DecodeShard validates strictly) rather than
// partially applied.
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

// applyTelemetry is the shared per-transport apply used by both the
// sharded path and the legacy current-leaf path: bandwidth, throughput,
// latency (partial-zero-gated), and per-type uptime heartbeat.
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
	// Both edges of a transport publish their own snapshot, and TPD's
	// store is last-writer-wins. Require all three fields to be > 0 so
	// a partial-zero snapshot from an edge whose probe never completed
	// can't clobber a good record written by the other edge.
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

// heartbeat records a transport's uptime heartbeat, at most once per
// heartbeatEvery whichever edge reports it (see telemetry_dedup.go). at is
// when the transport was seen up; zero means now.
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

// parseTelemetryShardPath returns the shard number for paths shaped
// "transports/telemetry/<sh>" (<sh> = lowercase 2-hex 00..0f), or false
// otherwise. Mirrors telemetrywire.LeafPath.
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

// parseTransportTimelinePath returns the transport UUID and date for
// paths shaped "transports/<uuid>/<YYYY-MM-DD>/timeline", or false
// otherwise. Date format is validated as fixed-width 10 chars with
// dashes at positions 4 and 7 — same shape MarshalBinary on a UTC
// date emits via time.Format("2006-01-02").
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

// noChangeFullEvery is how often a feed whose Roots stop changing is still
// applied in full: inside both the 5-minute registration TTL its transport
// list refreshes and the 90 s uptime heartbeat cadence (telemetry_dedup.go).
const noChangeFullEvery = 90 * time.Second

// appliedRoot is the tree hash of a reporter's last Root applied in full.
type appliedRoot struct {
	tree skycipher.SHA256
	at   time.Time
}

// rootIsRepeat reports whether r carries the same tree as the reporter's
// last Root applied in full, applied less than noChangeFullEvery ago.
//
// A visor republishes its Root every 45 s even when nothing changed; the
// objects are content-addressed, so on the wire that heartbeat is only the
// small signed Root — a "no change". TPD applied every such Root as if it
// were new: every telemetry shard and the whole transport list, for every
// visor, every 45 s. A repeat is skipped; the periodic full apply keeps
// registrations and uptime alive.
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
