// Package treestore pkg/cxo/treestore/publisher.go c2-net-cxo
// CXO publisher.
//
// The publisher maintains an in-memory tree of named entries. Each
// Put / Delete mutates the in-memory tree and (after a debounce
// window) re-builds the corresponding CXO object graph and saves a
// new Root. Content-addressing means unchanged subtrees keep the
// same hashes and are not re-fetched by subscribers — only the
// O(depth) chain of objects from the modified leaf up to the root
// gets re-encoded and re-broadcast.
package treestore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/node"
	cxotransport "github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// Publisher is a hierarchical CXO publisher. The in-memory tree
// is the authoritative state; CXO is the broadcast layer. Concurrent
// Put/Delete are safe; the publisher serializes its publish loop on
// a single goroutine so encoding always sees a consistent snapshot.
type Publisher struct {
	// redial is PubConfig.Redial.
	redial func(ctx context.Context, peer cipher.PubKey, addr net.Addr) bool
	// lastRoot is the Root most recently published; publishHook, when set,
	// receives every Root published after it (see SetPublishHook).
	lastRoot    atomic.Pointer[registry.Root]
	publishHook atomic.Pointer[func(*registry.Root)]

	log *logging.Logger

	cxoNode  *node.Node
	ownsNode bool // true when New constructed the node (NewWithDMSG path); Close should release it
	pk       cipher.PubKey
	sk       cipher.SecKey

	mu   sync.Mutex
	root *memNode
	// dirty is set whenever the in-memory tree has unpublished
	// changes; cleared by the publish loop after a successful Save.
	dirty bool

	// dirtyGen increments on every mutation that calls markDirty.
	// The publish loop captures dirtyGen at the moment it takes the
	// in-memory snapshot, then re-checks after publishRoot returns;
	// equality means no Put / Delete / PrunePrefix raced the publish,
	// so it's safe to clear dirty and promote freshSubs into the
	// per-memNode encode-cache. Inequality means a mutation landed
	// during the publish window — dirty stays set so the next tick
	// picks up the new state, and freshSubs is discarded to avoid
	// pinning the live tree to a stale pubHash that no longer
	// matches the encoded content.
	dirtyGen uint64

	// lastPublishNs is the UnixNano of the last successful publish (real
	// change OR heartbeat). runLoop's heartbeat re-publishes the current
	// Root when this is older than heartbeatInterval, so subscribers keep
	// receiving an inbound Root inside the CXO idle-watchdog window and
	// don't tear the connection down + re-dial (a full noise+PQ handshake)
	// on a quiet/static feed. A feed with real changes publishes via the
	// dirty path and resets this well inside the interval, so busy feeds
	// never pay the heartbeat, and a quiet feed's republish is a warm
	// encode-cache walk (no re-serialize).
	lastPublishNs atomic.Int64

	// errMu guards the last-publish-error introspection fields below.
	// Kept separate from mu so PublishState() (called from `skywire cli
	// visor state`) never contends with the publish loop that holds mu
	// across the clone/encode window. recordPublishErr is called on every
	// publishRoot terminal failure; clearPublishErr on every successful
	// Publish — so LastErr reflects only a STANDING failure. A transient
	// error the next tick cleared leaves these empty.
	errMu          sync.Mutex
	lastErrMsg     string
	lastErrType    string
	lastErrMissing bool
	lastErrNs      int64

	// allow gates which subscriber PKs may connect. nil-set means the
	// allowlist is disabled (any subscriber is accepted). NewWithDMSG
	// wires this state into the CXO node's OnSubscribeRemote hook
	// pre-NewNode so SetAllowlist takes effect immediately and there
	// is no window where the gate is unconfigured.
	allow *allowState

	// dropLeaves evicts a node's leaf bytes once it is published (see
	// Config.DropPublishedLeaves).
	dropLeaves bool

	// memoryEntries bounds the expanded tree, see Config.MemoryEntries.
	memoryEntries int
	// hydratedRoot is the root TreeNode a folded publisher was opened on.
	hydratedRoot skycipher.SHA256

	// onRecovered receives what a newer Root of this feed brought back. Under mu.
	onRecovered UpdateCallback

	// keepRoots is how many Roots runCleanup keeps (see Config.KeepRoots).
	keepRoots int

	batchWindow  time.Duration
	leadingEdge  bool
	wakeup       chan struct{}
	done         chan struct{}
	cleanupNudge chan struct{} // 1-buffered; non-blocking send from publishRoot
	cleanupDone  chan struct{} // closed when the cleanup goroutine exits
	stopOnce     sync.Once
}

// memNode is the in-memory mirror of a TreeNode. Children are kept
// sorted by name on demand (via sortedNames) so the on-the-wire
// encoding is deterministic and unchanged subtrees produce stable
// hashes across publishes.
type memNode struct {
	leaves map[string][]byte   // name → leaf value bytes (nil = not a leaf)
	subs   map[string]*memNode // name → child node (nil = not a sub-tree)

	// Per-publish encoding cache. pubHash is the hash this sub-node
	// resolved to in its last successful publish. cached is true when
	// the in-memory state has not changed since that publish, so the
	// next publish can place pubHash directly into the parent's
	// TreeEntry and skip both the recursive encodeNode walk and the
	// encoder.Serialize/Cache.Set chain entirely. Container.Save's
	// reference walk increments the rc on the cached hash without
	// recursing into it (lines 156-167 of skyobject/unpack.go), so the
	// underlying CXO objects stay alive across publishes as long as
	// each successive Root references the same hash.
	//
	// Any mutation that touches this node OR any descendant clears
	// cached on every node along the path from the root.
	pubHash skycipher.SHA256
	cached  bool

	// mutSeq is a monotonic stamp bumped on every invalidation of this
	// node (see invalidatePath). It lets publishIfDirty promote the
	// encode-cache per-subtree instead of all-or-nothing: the snapshot
	// clone copies mutSeq, encodeNode records it on each freshSub, and
	// promotion only re-caches a subtree whose live mutSeq still matches
	// the snapshot's — i.e. that specific subtree wasn't re-mutated
	// during the publish. Without this, any single concurrent Put during
	// the (multi-second) encode discarded the WHOLE freshSubs promotion,
	// so under sustained churn (dmsg-discovery's ~160 reg/s) the cache
	// never persisted and every publish re-serialized nearly the whole
	// tree — the GC-bound CPU seen in production.
	mutSeq uint64

	// evictedFrom, when set, is the published TreeNode that holds the
	// leaf values this node keeps as nil (see evict.go).
	evictedFrom skycipher.SHA256

	// folded, when set, means the sub-tree lives only in the store as the
	// TreeNode pubHash: leaves and subs are nil until expand reads it back.
	folded bool

	// touched is the treeTouchSeq stamp of the last access, for foldToBudget.
	touched uint64
}

// treeMutSeq is the process-wide monotonic source for memNode.mutSeq.
// A single shared counter is fine: mutSeq values are only ever compared
// to the same node's own earlier value, and any re-invalidation yields a
// strictly larger stamp, so "changed since snapshot" is detected
// regardless of which publisher produced the intervening bump.
var treeMutSeq atomic.Uint64

func newMemNode() *memNode {
	return &memNode{
		leaves: make(map[string][]byte),
		subs:   make(map[string]*memNode),
	}
}

// Config bundles publisher tunables. Zero values use defaults.
type Config struct {
	// BatchWindow is how long to wait after a mutation before
	// publishing. Zero or negative means publish immediately on
	// every change. The default is 1 second — short enough to feel
	// live, long enough to coalesce bursts.
	BatchWindow time.Duration

	// LeadingEdge publishes the first change after a quiet BatchWindow at
	// once and coalesces only the changes that follow it, for chat feeds.
	LeadingEdge bool

	// Logger overrides the default tag-based logger.
	Logger *logging.Logger

	// SubscriberAllowlist, when non-nil, restricts which remote PKs
	// may subscribe to the publisher's feed. nil means the gate is
	// disabled (any subscriber accepted, the historical default). An
	// empty non-nil slice means "no subscribers allowed yet" — useful
	// when staging a feed before authorizing peers via SetAllowlist.
	//
	// Callers using New directly with their own CXO node are
	// responsible for wiring the node's OnSubscribeRemote hook to
	// consult Publisher.AllowsSubscriber. NewWithDMSG wires it
	// automatically.
	SubscriberAllowlist []cipher.PubKey

	// DropPublishedLeaves keeps no leaf bytes in memory for a sub-tree
	// once it is published. They are read back from the store when the
	// sub-tree changes or is read. For feeds whose old sub-trees are large
	// and settled, such as one per day.
	DropPublishedLeaves bool

	// MemoryEntries, when positive, bounds how many entries (leaves and
	// sub-trees) of published sub-trees stay in memory. Past it the least
	// recently used published sub-trees fold into their stored hash and are
	// read back from the store when touched. It implies DropPublishedLeaves.
	MemoryEntries int

	// KeepRoots is how many of the newest Roots the cleanup sweep keeps,
	// so a subscriber still filling an older Root can fetch its objects.
	// Zero or less keeps one.
	KeepRoots int

	// sharedAllow is set internally by NewWithDMSG when it builds the
	// allowState before constructing the CXO node, so the OnSubscribeRemote
	// closure and the resulting Publisher share the same state. Not
	// exported.
	sharedAllow *allowState
}

// PubConfig configures NewWithDMSG. Mirrors the relevant CXO knobs
// so callers don't need to reach into the lower-level node config
// just to set a data directory.
type PubConfig struct {
	BatchWindow time.Duration   // see Config.BatchWindow
	LeadingEdge bool            // see Config.LeadingEdge
	Logger      *logging.Logger // see Config.Logger
	InMemoryDB  bool            // forwarded to skyobject.Config
	DataDir     string          // forwarded to skyobject.Config (ignored if InMemoryDB)
	// DmsgPort overrides the listener port; zero falls back to
	// cxotransport.DefaultCXOPort. Multiple publishers under the same
	// PK can coexist as long as they use distinct ports — useful for
	// hosting independent CXO feeds on a single visor.
	DmsgPort uint16

	// SubscriberAllowlist, when non-nil, gates the OnSubscribeRemote
	// hook so only listed PKs may subscribe. See Config.SubscriberAllowlist.
	SubscriberAllowlist []cipher.PubKey

	// NoSyncCXDS forwards to skyobject.Config.NoSyncCXDS — opens the
	// underlying CXDS + IdxDB bbolt stores with NoSync=true. Use this
	// for publishers whose data is content-addressed and rebuildable
	// from the in-memory tree on every BatchWindow tick (typical for
	// visor-side stats / user-feed / pair / group publishers).
	// Trade-off: skip fdatasync per commit → far less disk write
	// amplification, at the cost of losing the most recent batch on
	// a hard crash. Acceptable because the publisher republishes from
	// memory on restart.
	NoSyncCXDS bool

	// DropPublishedLeaves, see Config.DropPublishedLeaves.
	DropPublishedLeaves bool

	// MemoryEntries, see Config.MemoryEntries.
	MemoryEntries int

	// KeepRoots, see Config.KeepRoots.
	KeepRoots int

	// Dial, when set, is how the node dials peers instead of a plain dmsg
	// dial (cxotransport.DMSGFactory.Dial).
	Dial func(ctx context.Context, addr dmsg.Addr) (net.Conn, error)
	// Redial, when set, is asked on each AnnounceTo about the live conn to the
	// peer; true closes it so the announce dials again.
	Redial func(ctx context.Context, peer cipher.PubKey, addr net.Addr) bool
}

// NewWithDMSG is a convenience wrapper around New: it constructs a
// CXO node attached to dmsgC, enables DMSG transport, and hands back
// a Publisher with the resulting node already wired. The Publisher
// owns the node — Close releases both.
func NewWithDMSG(dmsgC *dmsg.Client, sk cipher.SecKey, conf PubConfig) (*Publisher, error) {
	cfg := node.NewConfig()
	// Bind the CXO node's identity to the publisher's keypair so the
	// node's handshake-advertised PK matches the feed PK. Otherwise
	// the CXO node generates a random keypair and remote peers see a
	// different PK than they expect from the feed metadata — which
	// breaks any subscriber-allowlist that uses the feed PK as the
	// gating identity (the per-pair-feed pattern relies on this).
	cfg.SecKey = skycipher.SecKey(sk)
	cfg.Config = skyobject.NewConfig()
	cfg.Config.InMemoryDB = conf.InMemoryDB
	cfg.Config.NoSyncCXDS = conf.NoSyncCXDS
	if conf.DataDir != "" {
		cfg.Config.DataDir = conf.DataDir
	}
	// We're DMSG-only — disable the CXO node's default TCP/UDP/RPC
	// listeners. They default to :8870 / :8871 / "" respectively, and
	// hardcoded ports mean two Publishers in the same process collide
	// on bind. None of those listeners are reachable through DMSG
	// anyway.
	cfg.TCP.Listen = ""
	cfg.UDP.Listen = ""
	cfg.RPC = ""

	// Build the allowState before NewNode so the OnSubscribeRemote
	// closure captures live state. Wired even when the allowlist is
	// disabled (nil set) so SetAllowlist can later raise the gate
	// without restarting the node.
	allow := newAllowState(conf.SubscriberAllowlist)
	cfg.OnSubscribeRemote = subscribeHook(allow)

	sweepUnreachable(cfg.Config, conf.Logger)
	cxoNode, err := node.NewNode(cfg)
	if err != nil {
		return nil, err
	}
	port := conf.DmsgPort
	if port == 0 {
		port = cxotransport.DefaultCXOPort
	}
	factory := cxotransport.NewDMSGFactory(dmsgC, port)
	factory.Dial = conf.Dial
	if err := cxoNode.EnableDMSG(factory); err != nil {
		_ = cxoNode.Close() //nolint:errcheck
		return nil, err
	}

	p, err := New(cxoNode, sk, Config{
		BatchWindow:         conf.BatchWindow,
		LeadingEdge:         conf.LeadingEdge,
		Logger:              conf.Logger,
		sharedAllow:         allow,
		DropPublishedLeaves: conf.DropPublishedLeaves,
		KeepRoots:           conf.KeepRoots,
		MemoryEntries:       conf.MemoryEntries,
	})
	if err != nil {
		_ = cxoNode.Close() //nolint:errcheck
		return nil, err
	}
	p.ownsNode = true
	p.redial = conf.Redial
	return p, nil
}

// NewWithTCP is the native-TCP analog of NewWithDMSG: it constructs a
// CXO node that listens on listenAddr over the node's built-in TCP
// transport (no dmsg, no discovery) and hands back a Publisher with the
// node already wired. Use this for standalone / dmsg-free deployments
// where peers connect by an explicit tcp address rather than a
// discovery-resolved PK (see Subscriber.ConnectTCP). The Publisher owns
// the node — Close releases both.
//
// listenAddr is a "host:port" (e.g. ":8870"). Each node binds its own
// listener, so distinct feeds hosted in the same process need distinct
// addresses. The node identity is bound to sk (so the handshake-
// advertised PK matches the feed PK), mirroring NewWithDMSG.
func NewWithTCP(listenAddr string, sk cipher.SecKey, conf PubConfig) (*Publisher, error) {
	cfg := node.NewConfig()
	// Bind the CXO node's identity to the publisher's keypair so remote
	// peers see the feed PK on the handshake — same rationale as
	// NewWithDMSG (subscriber-allowlist gating keys off the feed PK).
	cfg.SecKey = skycipher.SecKey(sk)
	cfg.Config = skyobject.NewConfig()
	cfg.Config.InMemoryDB = conf.InMemoryDB
	cfg.Config.NoSyncCXDS = conf.NoSyncCXDS
	if conf.DataDir != "" {
		cfg.Config.DataDir = conf.DataDir
	}
	// Native-TCP transport: keep the TCP listener (NewNode starts it when
	// TCP.Listen != ""), and disable UDP / RPC / dmsg. We do NOT call
	// EnableDMSG.
	cfg.TCP.Listen = listenAddr
	cfg.UDP.Listen = ""
	cfg.RPC = ""

	allow := newAllowState(conf.SubscriberAllowlist)
	cfg.OnSubscribeRemote = subscribeHook(allow)

	sweepUnreachable(cfg.Config, conf.Logger)
	cxoNode, err := node.NewNode(cfg)
	if err != nil {
		return nil, err
	}

	p, err := New(cxoNode, sk, Config{
		BatchWindow:         conf.BatchWindow,
		LeadingEdge:         conf.LeadingEdge,
		Logger:              conf.Logger,
		sharedAllow:         allow,
		DropPublishedLeaves: conf.DropPublishedLeaves,
		KeepRoots:           conf.KeepRoots,
		MemoryEntries:       conf.MemoryEntries,
	})
	if err != nil {
		_ = cxoNode.Close() //nolint:errcheck
		return nil, err
	}
	p.ownsNode = true
	return p, nil
}

// New constructs a Publisher backed by the given CXO node. The feed
// PK is derived from sk — the node's own keypair, by convention.
// The publish loop starts immediately; call Close to stop it.
//
// If a previous run published Roots under this PK, New does NOT
// repopulate the in-memory tree from them. Callers that need to
// resume from on-disk state should re-Put the entries themselves.
// (For the visor stats use case, the bbolt store IS the source of
// truth — the publisher is regenerated from it on each startup.)
func New(cxoNode *node.Node, sk cipher.SecKey, conf Config) (*Publisher, error) {
	if conf.BatchWindow <= 0 {
		conf.BatchWindow = time.Second
	}
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("cxo-treestore")
	}

	pk, err := sk.PubKey()
	if err != nil {
		return nil, err
	}

	skyPK := skycipher.PubKey(pk)
	if !cxoNode.Sharing(skyPK) {
		if err := cxoNode.Share(skyPK); err != nil {
			return nil, err
		}
	}

	allow := conf.sharedAllow
	if allow == nil {
		allow = newAllowState(conf.SubscriberAllowlist)
	}

	p := &Publisher{
		log:          conf.Logger,
		cxoNode:      cxoNode,
		pk:           pk,
		sk:           sk,
		root:         newMemNode(),
		allow:        allow,
		batchWindow:  conf.BatchWindow,
		leadingEdge:  conf.LeadingEdge,
		wakeup:       make(chan struct{}, 1),
		done:         make(chan struct{}),
		cleanupNudge: make(chan struct{}, 1),
		cleanupDone:  make(chan struct{}),
	}
	p.memoryEntries = conf.MemoryEntries
	p.dropLeaves = conf.DropPublishedLeaves || p.memoryEntries > 0
	p.keepRoots = max(conf.KeepRoots, 1)
	// Hydrate the in-memory tree from the previously-published Root on
	// the underlying CXO node, if one exists. Without this, every
	// process restart starts from an empty memNode — the next Put
	// publishes a Root whose Refs point to a TreeNode containing only
	// that one new leaf, and subscribers' applySnapshot replaces their
	// cache with the truncated tree (every historical leaf gets emitted
	// as a delete event). The bbolt-persisted CXO objects survive the
	// restart, so the previous Root is reachable via Container.LastRoot;
	// walking it back into the memNode keeps publish continuity across
	// process boundaries. Errors here degrade to the empty-tree fallback
	// (the existing behavior) so a corrupted on-disk state can't block
	// the publisher from coming up — but log at Warn so the operator-
	// visible signal is loud enough to investigate: silent fallback
	// looks exactly like the pre-fix bug from a subscriber's perspective.
	if err := p.hydrateFromContainer(); err != nil {
		conf.Logger.WithError(err).
			Warn("treestore-pub: hydrate from container failed; starting with empty tree (any previously-published leaves will not be in the next published Root)")
	}
	if !p.dropLeaves || p.memoryEntries > 0 {
		p.watchOwnFeed()
	}
	go p.runLoop()
	go p.runCleanupLoop()
	return p, nil
}

// hydrateFromContainer walks the previously-published Root for this
// publisher's feed (if any) and rebuilds p.root from it. Returns nil
// when the feed has no prior state (fresh publisher); a non-nil error
// is logged but doesn't block publisher startup (caller falls back to
// the empty-tree default).
//
// Idempotent — safe to call before goroutines start (Publisher.New
// pattern) and serves as the recovery path for any future "wipe the
// in-memory tree and rebuild" use case. Locking is intentionally
// absent: callers hold the only reference to p.root at this point.
func (p *Publisher) hydrateFromContainer() error {
	c := p.cxoNode.Container()
	skyPK := skycipher.PubKey(p.pk)
	nonce := c.ActiveHead(skyPK)
	if nonce == 0 {
		// No active head for this feed — fresh publisher state, no
		// hydration needed. Not an error.
		return nil
	}
	r, err := c.LastRoot(skyPK, nonce)
	if err != nil {
		return fmt.Errorf("LastRoot: %w", err)
	}
	if r == nil || len(r.Refs) == 0 {
		return nil
	}
	// Folded, a Root with a hole keeps it and stops every publish (#157). Read
	// in full instead, it drops what is gone and is published again whole.
	whole := rootWhole(c, r)
	if p.memoryEntries > 0 && whole {
		p.hydrateFolded(r)
		return nil
	}
	hydrated, err := p.treeOf(r)
	if err != nil {
		if p.memoryEntries > 0 {
			// Folded, the readable part is still published. An empty tree
			// would tell every member the whole history was deleted.
			p.log.WithError(err).Warn("treestore-pub: cannot read the last Root in full; opening it folded")
			p.hydrateFolded(r)
			return nil
		}
		return err
	}
	p.root = hydrated
	if !whole {
		p.log.Warn("treestore-pub: the last Root of this feed has objects missing; publishing it again without them")
		p.markDirty()
	}
	return nil
}

// rootWhole reports whether every object Root r reaches is in the store.
func rootWhole(c *skyobject.Container, r *registry.Root) bool {
	seen := map[skycipher.SHA256]struct{}{}
	err := c.Walk(r, func(h skycipher.SHA256, _ int) (bool, error) {
		if _, ok := seen[h]; ok || h == (skycipher.SHA256{}) {
			return false, nil
		}
		seen[h] = struct{}{}
		return true, nil
	})
	return err == nil
}

// hydrateMemNode is the publisher-side counterpart to subscriber.go's
// walkTree: same TreeNode decode loop, but builds a memNode tree
// (with sub-nodes nested by name) instead of a flat path→value map.
// The shape matches what encodeNode produces, so a subsequent publish
// against the hydrated tree round-trips through publishRoot and
// produces a Root identical to the one we just read — until a Put
// mutates a path, after which the dirty-path-only re-encode keeps
// the unchanged subtrees stable.
// dropped accumulates "<path>/<name>(<hash16>)" for each sub-object ref that
// could not be resolved from CXDS (the filling-trap's persisted form). Such a
// ref is SKIPPED rather than aborting the whole hydrate, so the intact subtrees
// survive a restart; path threads the ancestor names for a locatable label.
// With drop set a sub-tree that came back whole is not copied into memory: its
// leaves stay in the store the way a published sub-tree does (see evict.go), and
// it counts as already published so the next publish reuses its hash.
func hydrateMemNode(up registry.Pack, node *TreeNode, dest *memNode, dropped *[]string, path string, drop bool) error {
	entries, missing, err := readTreeEntries(up, node)
	if err != nil {
		return err
	}
	if missing {
		// What is left of this level stays in memory. Read back from a store
		// that lost part of it, it would fail every publish.
		*dropped = append(*dropped, path+"(entries)")
		drop = false
	}
	for _, entry := range entries {
		if len(entry.Leaf) > 0 {
			if drop && path != "" {
				dest.leaves[entry.Name] = nil
			} else {
				dest.leaves[entry.Name] = append([]byte(nil), entry.Leaf...)
			}
			continue
		}
		if entry.Sub.Hash == (skycipher.SHA256{}) {
			continue
		}
		childPath := entry.Name
		if path != "" {
			childPath = path + "/" + entry.Name
		}
		var sub TreeNode
		if err := entry.Sub.Value(up, &sub); err != nil {
			// Best-effort: a missing (unbacked) sub-object drops only its own
			// subtree — name the culprit hash and continue with the rest. A
			// non-missing decode error is real corruption; still abort.
			if isMissingObject(err) {
				*dropped = append(*dropped, fmt.Sprintf("%s(%s)", childPath, entry.Sub.Hash.Hex()[:16]))
				continue
			}
			return err
		}
		child := newMemNode()
		before := len(*dropped)
		if err := hydrateMemNode(up, &sub, child, dropped, childPath, drop); err != nil {
			return err
		}
		if drop {
			if slices.ContainsFunc(slices.Collect(maps.Values(child.leaves)), func(v []byte) bool { return v == nil }) {
				child.evictedFrom = entry.Sub.Hash
			}
			if len(*dropped) == before {
				child.pubHash, child.cached = entry.Sub.Hash, true
			}
		}
		dest.subs[entry.Name] = child
	}
	return nil
}

// readTreeEntries reads the entries of node. missing reports that part of
// its list is gone from the store; the rest is returned.
func readTreeEntries(up registry.Pack, node *TreeNode) (entries []TreeEntry, missing bool, err error) {
	n, err := node.Children.Len(up)
	if err != nil {
		if isMissingObject(err) {
			return nil, true, nil
		}
		return nil, false, err
	}
	for i := range n {
		var entry TreeEntry
		if _, err := node.Children.ValueByIndex(up, i, &entry); err != nil {
			if isMissingObject(err) {
				missing = true
				continue
			}
			return nil, false, err
		}
		entries = append(entries, entry)
	}
	return entries, missing, nil
}

// Feed returns the public key of the feed. Subscribers connect using
// this PK.
func (p *Publisher) Feed() cipher.PubKey {
	return p.pk
}

// Subscriptions returns the conns on which peer holds a live subscription to
// this feed (each receives every Root this publisher sends, heartbeats
// included), in no particular order. A peer can hold more than one: the conn
// this side dialed to announce and the one the peer dialed itself.
func (p *Publisher) Subscriptions(peer cipher.PubKey) []*node.Conn {
	want := skycipher.PubKey(peer)
	var out []*node.Conn
	for _, c := range p.cxoNode.ConnectionsOfFeed(skycipher.PubKey(p.pk)) {
		if c.PeerID() == want {
			out = append(out, c)
		}
	}
	return out
}

// Node returns the underlying CXO node. Exposed so callers can
// attach a Subscriber to the same node via NewSubscriberOnNode —
// the per-pair-feed pattern uses one node per pair side, listening
// on the deterministic pair port, hosting both the publisher's own
// feed and a subscriber to the peer's feed. Mutating the returned
// node directly is unsupported; treat it as read-only state.
func (p *Publisher) Node() *node.Node {
	return p.cxoNode
}

// Stats returns the underlying CXO node's publisher-side health
// snapshot. Pass-through to node.Node.Stats() for callers that
// only have a Publisher handle in scope. See node.PublisherStats
// for counter semantics.
func (p *Publisher) Stats() node.PublisherStats {
	return p.cxoNode.Stats()
}

// PublishState is a secrets-free snapshot of this feed's publish
// health, surfaced by `skywire cli visor state` under .cxo. It exposes
// the exact freeze signature — Dirty (in-memory changes awaiting
// publish) alongside a climbing SecsSinceOKPublish and a standing
// LastErr — so a stuck feed (the failure mode behind TPD under-
// reporting a visor's transports) is a single query against the live
// visor, local or --via dmsg://<pk>, not a log hunt.
type PublishState struct {
	FeedPK             string  `json:"feed_pk"`
	Dirty              bool    `json:"dirty"`
	DirtyGen           uint64  `json:"dirty_gen"`
	LeafCount          int     `json:"leaf_count"`
	NodeCount          int     `json:"node_count"`
	SecsSinceOKPublish float64 `json:"secs_since_ok_publish"`
	LastErr            string  `json:"last_err,omitempty"`
	LastErrType        string  `json:"last_err_type,omitempty"`
	LastErrMissingObj  bool    `json:"last_err_is_missing_object,omitempty"`
	SecsSinceErr       float64 `json:"secs_since_err,omitempty"`
	// Frozen is true when there is a STANDING publish error AND the
	// in-memory tree has unpublished changes: the feed has advanced but
	// no Root has been saved since the failure, so subscribers (e.g.
	// TPD) are pinned to a stale snapshot. A transient error the next
	// tick cleared leaves LastErr empty and this false.
	Frozen bool `json:"frozen"`
}

// PublishState returns a live introspection snapshot of this feed's
// publish health. Cheap: one mu-guarded tree count plus atomic/errMu
// loads; safe to call concurrently with the publish loop.
func (p *Publisher) PublishState() PublishState {
	p.mu.Lock()
	dirty := p.dirty
	gen := p.dirtyGen
	leaves, nodes := countTree(p.root)
	p.mu.Unlock()

	st := PublishState{
		FeedPK:    p.pk.Hex(),
		Dirty:     dirty,
		DirtyGen:  gen,
		LeafCount: leaves,
		NodeCount: nodes,
	}
	if last := p.lastPublishNs.Load(); last != 0 {
		st.SecsSinceOKPublish = time.Since(time.Unix(0, last)).Seconds()
	}

	p.errMu.Lock()
	st.LastErr = p.lastErrMsg
	st.LastErrType = p.lastErrType
	st.LastErrMissingObj = p.lastErrMissing
	if p.lastErrNs != 0 {
		st.SecsSinceErr = time.Since(time.Unix(0, p.lastErrNs)).Seconds()
	}
	p.errMu.Unlock()

	st.Frozen = dirty && st.LastErr != ""
	return st
}

// recordPublishErr stores a standing publish failure for PublishState.
func (p *Publisher) recordPublishErr(err error) {
	p.errMu.Lock()
	p.lastErrMsg = err.Error()
	p.lastErrType = fmt.Sprintf("%T", err)
	p.lastErrMissing = isMissingObject(err)
	p.lastErrNs = time.Now().UnixNano()
	p.errMu.Unlock()
}

// clearPublishErr drops any standing publish failure after a success.
func (p *Publisher) clearPublishErr() {
	p.errMu.Lock()
	if p.lastErrMsg != "" {
		p.lastErrMsg = ""
		p.lastErrType = ""
		p.lastErrMissing = false
		p.lastErrNs = 0
	}
	p.errMu.Unlock()
}

// countTree walks the in-memory tree and returns the total leaf and
// node counts. Callers must hold p.mu.
func countTree(n *memNode) (leaves, nodes int) {
	if n == nil {
		return 0, 0
	}
	nodes = 1
	for _, v := range n.leaves {
		if v != nil {
			leaves++
		}
	}
	for _, sub := range n.subs {
		l, nn := countTree(sub)
		leaves += l
		nodes += nn
	}
	return leaves, nodes
}

// SetAllowlist atomically replaces the subscriber allowlist. nil
// disables the gate (any subscriber accepted). An empty non-nil
// slice closes the gate to all subscribers — useful for staging a
// feed before authorizing peers.
//
// A subscriber that is no longer listed loses its subscription at once.
func (p *Publisher) SetAllowlist(pks []cipher.PubKey) {
	p.allow.replace(pks)
	if pks == nil || p.cxoNode == nil {
		return
	}
	// Not on this goroutine: the caller may be a callback of the node.
	go func() {
		for _, c := range p.cxoNode.ConnectionsOfFeed(skycipher.PubKey(p.pk)) {
			if !p.allow.permits(subscriberKey(c)) {
				c.Unsubscribe(skycipher.PubKey(p.pk))
			}
		}
	}()
}

// Allowlist returns a snapshot of the current allowed PKs. nil means
// the gate is disabled (open to all).
func (p *Publisher) Allowlist() []cipher.PubKey {
	return p.allow.list()
}

// Denied returns a snapshot of subscribers the allowlist has turned away
// (most-recent first). Diagnostic surface for `skywire cli visor state`:
// a denied PK that isn't the consuming service's expected key is the tell
// that the service dials in under a different CXO node identity than the
// one the operator allowlisted.
func (p *Publisher) Denied() []DeniedSub {
	return p.allow.deniedList()
}

// AllowsSubscriber reports whether a subscribe request from pk would
// pass the gate. NewWithDMSG wires this into the underlying CXO
// node's OnSubscribeRemote hook automatically. Callers using New
// directly with their own CXO node should consult this method from
// their own hook implementation.
func (p *Publisher) AllowsSubscriber(pk cipher.PubKey) bool {
	return p.allow.permits(pk)
}

// AnnounceTo brings up (or refreshes) a CXO conn to peerPK over the
// publisher's underlying DMSG transport. This is a "say hello" call:
// it doesn't subscribe peerPK to anything, just establishes the
// conn so the peer's CXO node can see this publisher and subscribe
// to the publisher's feed in the reverse direction.
//
// Used by the visor-stats subsystem to dial the Transport Discovery
// once at boot and on each reconcile tick — TPD's CXO subscriber
// then sees the inbound conn and subscribes to the visor's feed
// (PK = visor PK = the publisher feed). Idempotent: returns nil for
// an existing live conn, redials if the previous conn has dropped.
func (p *Publisher) AnnounceTo(ctx context.Context, peerPK cipher.PubKey) error {
	if peerPK == p.pk {
		// The consumer runs in this process on this node (a visor that
		// embeds the service): it takes Roots through SetPublishHook, and
		// there is nobody to dial.
		return nil
	}
	if p.cxoNode == nil {
		return errors.New("treestore: publisher has no cxo node")
	}
	dmsgT := p.cxoNode.DMSG()
	if dmsgT == nil {
		return errors.New("treestore: publisher has no dmsg transport")
	}
	if p.redial != nil {
		if addr, ok := dmsgT.PeerAddr(peerPK); ok && p.redial(ctx, peerPK, addr) {
			dmsgT.Drop(peerPK)
		}
	}
	_, err := dmsgT.ConnectPK(ctx, peerPK)
	return err
}

// Put stores a value at the given path. The path is split on '/'
// into segments; intermediate sub-nodes are created as needed.
// Putting at a path currently held by a sub-tree (or vice versa)
// returns ErrPathConflict — the caller must Delete the existing
// entry first.
func (p *Publisher) Put(path string, value []byte) error {
	segs, err := SplitPath(path)
	if err != nil {
		return err
	}
	if len(segs) == 0 {
		return errors.New("treestore: cannot Put at empty path (root)")
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.expandPath(segs[:len(segs)-1])
	if err := putAt(p.root, segs, append([]byte(nil), value...)); err != nil {
		return err
	}
	p.expandPath(segs[:len(segs)-1]) // stamps the nodes putAt created
	p.markDirty()
	return nil
}

// Get reads the value at path. Returns (nil, false) if the path is
// absent or addresses a sub-tree rather than a leaf.
func (p *Publisher) Get(path string) ([]byte, bool) {
	segs, err := SplitPath(path)
	if err != nil || len(segs) == 0 {
		return nil, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expandPath(segs[:len(segs)-1])
	v, ok := getAt(p.root, segs)
	if !ok {
		return nil, false
	}
	if v == nil {
		parent := walkLivePath(p.root, segs[:len(segs)-1])
		if parent == nil {
			return nil, false
		}
		if v, ok = p.readEvicted(parent)[segs[len(segs)-1]]; !ok {
			return nil, false
		}
	}
	out := make([]byte, len(v))
	copy(out, v)
	return out, true
}

// PutOp is a single (path, value) pair for a batched Put. A nil
// Value means "delete this path" — folded into the batch instead
// of demanding a separate Delete call (which would re-acquire the
// mutex on its own). Putting at a path currently held by a sub-tree
// returns ErrPathConflict on the FIRST conflicting op; ops before
// the conflict are applied, ops after are skipped.
type PutOp struct {
	Path  string
	Value []byte // nil = delete
}

// PutBatch applies the given (path, value) pairs in a single
// mutex-acquire + single markDirty. Mirror of Put / Delete for
// callers that produce many writes per logical tick — the stats
// Tracker's sample loop is the motivating case (one write per
// mirror tier × service, currently each one taking the publisher
// mutex individually + contending against the publisher's runLoop).
//
// On a per-op error (path-segment validation, conflict, etc.) the
// batch stops at that op; ops already applied stay in the tree and
// will be flushed by the next publish cycle. Returns the first
// error encountered, with the index of the failing op in its
// message.
//
// Path validation happens before the mutex is taken so a bad input
// fails fast without blocking concurrent readers.
func (p *Publisher) PutBatch(ops []PutOp) error {
	if len(ops) == 0 {
		return nil
	}
	type prep struct {
		segs []string
		val  []byte // nil for delete
	}
	prepared := make([]prep, 0, len(ops))
	for i, op := range ops {
		segs, err := SplitPath(op.Path)
		if err != nil {
			return fmt.Errorf("treestore: PutBatch[%d] %q: %w", i, op.Path, err)
		}
		if len(segs) == 0 {
			return fmt.Errorf("treestore: PutBatch[%d]: cannot Put at empty path (root)", i)
		}
		var val []byte
		if op.Value != nil {
			val = append([]byte(nil), op.Value...)
		}
		prepared = append(prepared, prep{segs: segs, val: val})
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	applied := false
	for i, pr := range prepared {
		p.expandPath(pr.segs[:len(pr.segs)-1])
		if pr.val == nil {
			if deleteAt(p.root, pr.segs) {
				applied = true
			}
			continue
		}
		if err := putAt(p.root, pr.segs, pr.val); err != nil {
			if applied {
				p.markDirty()
			}
			return fmt.Errorf("treestore: PutBatch[%d] %q: %w", i, ops[i].Path, err)
		}
		p.expandPath(pr.segs[:len(pr.segs)-1]) // stamps the nodes putAt created
		applied = true
	}
	if applied {
		p.markDirty()
	}
	return nil
}

// Delete removes a single leaf. If the path addresses a sub-tree, it
// is left unchanged and ErrPathIsSubtree is returned (use
// PrunePrefix to remove a sub-tree). Empty intermediate sub-nodes
// left behind by a delete are pruned automatically.
func (p *Publisher) Delete(path string) error {
	segs, err := SplitPath(path)
	if err != nil {
		return err
	}
	if len(segs) == 0 {
		return errors.New("treestore: cannot Delete root")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expandPath(segs[:len(segs)-1])
	removed := deleteAt(p.root, segs)
	if removed {
		p.markDirty()
	}
	return nil
}

// PrunePrefix removes every leaf at-or-under prefix and the
// containing sub-tree. Used by rolling-window cleanup. The empty
// prefix clears the entire tree.
func (p *Publisher) PrunePrefix(prefix string) error {
	segs, err := SplitPath(prefix)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(segs) == 0 {
		p.root = newMemNode()
		p.markDirty()
		return nil
	}
	p.expandPath(segs[:len(segs)-1])
	if pruneAt(p.root, segs) {
		p.markDirty()
	}
	return nil
}

// Walk invokes fn for every leaf at-or-under prefix. Visitation
// order is sorted by full path. Returning false from fn aborts
// iteration. The visitor receives copies of the value bytes — it's
// safe to retain them across calls.
func (p *Publisher) Walk(prefix string, fn func(path string, value []byte) bool) {
	segs, err := SplitPath(prefix)
	if err != nil {
		return
	}
	canonical := joinSegs(segs) // strip any trailing "/" the caller passed
	p.mu.Lock()
	defer p.mu.Unlock()

	p.expandPath(segs)
	startNode := p.root
	for _, seg := range segs {
		next, ok := startNode.subs[seg]
		if !ok {
			return
		}
		startNode = next
	}
	walkLeaves(startNode, canonical, fn, p.readEvicted, p.walkFolded)
}

// flushTimeout bounds how long Flush waits for the publish loop to
// clear the dirty flag.
//
// The wait used to be unbounded, which reads as "correct, just slow"
// but isn't: publishIfDirty leaves dirty SET whenever publishRoot
// returns an error, and a publisher whose CXO node or store has gone
// away fails every attempt. So a Flush in that state spun the wakeup
// loop forever, and since Close flushes first, Close never returned
// either — one wedged publisher hung its whole process. Seen in the
// skychat group tests: a failing test's t.Cleanup blocked in
// Publisher.Close, which turned a readable assertion failure into a
// package-wide "test timed out" panic with no failing test named.
const flushTimeout = 5 * time.Second

// heartbeatInterval is how often runLoop re-publishes the current Root
// on a QUIET feed (one with no real changes) so subscribers keep
// receiving an inbound Root and their CXO connection stays alive. It
// MUST be shorter than BOTH keepalive-relevant thresholds so a healthy-
// but-quiet conn is never torn down + re-dialed (a full noise+PQ
// handshake): the CXO node idle watchdog (idleWatchdogThreshold = 90s,
// pkg/cxo/node) AND the subscriber reconnect-on-quiet watchdog
// (reconnectQuietThreshold = 60s, pkg/cxo/treestore/subscriber.go). 45s
// clears both with margin; a genuinely stalled feed still stops emitting
// heartbeats, so the 60s reconnect safety net recovers it as intended.
const heartbeatInterval = 45 * time.Second

// Flush blocks until pending changes have been published, or
// returns nil immediately if there are none. Useful in tests where
// the caller wants deterministic post-Put state.
//
// Returns an error if the publish loop hasn't caught up within
// flushTimeout — the pending changes stay pending, and it's the
// caller's call whether that's fatal.
func (p *Publisher) Flush() error {
	deadline := time.Now().Add(flushTimeout)
	for {
		p.mu.Lock()
		dirty := p.dirty
		p.mu.Unlock()
		if !dirty {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("treestore: flush did not complete within %s; the publish loop is not clearing dirty state", flushTimeout)
		}
		// Trigger a wakeup and yield. The publish loop will clear
		// dirty if Save succeeds.
		select {
		case p.wakeup <- struct{}{}:
		default:
		}
		time.Sleep(time.Millisecond)
	}
}

// Close stops the publish loop. Pending changes are flushed before
// returning. If the publisher owns its CXO node (NewWithDMSG path),
// the node is also closed. Idempotent.
func (p *Publisher) Close() error {
	var firstErr error
	p.stopOnce.Do(func() {
		// Best-effort flush before signaling stop — and best-effort
		// means the timeout is logged, not returned: an unpublishable
		// tree must not stop us from tearing the publisher down.
		if err := p.Flush(); err != nil {
			p.log.WithError(err).Warn("treestore: close: flushing pending changes failed; closing anyway")
		}
		close(p.done)
		// Wait for the cleanup goroutine to drain its final sweep.
		// Bounded since RemoveObjects is O(CXDS size), but for
		// in-memory CXDS this completes in milliseconds.
		<-p.cleanupDone
		if p.ownsNode && p.cxoNode != nil {
			if err := p.cxoNode.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})
	return firstErr
}

// runCleanupLoop drops superseded Roots and frees CXDS entries whose
// reference count fell to zero. CXO never auto-deletes — every
// publish leaves the previous Root and its tree at rc≥1, and the
// changed leaves from the prior tree become orphaned (rc=0 but
// kept in CXDS). Without this sweep, in-process memory grows by
// roughly one published payload per publish (60s tick × ~5 MB/publish
// = ~5 GB / day for the TPD metrics+uptime publishers — exactly the
// leak that hit production with 96.8% of TPD's heap living under
// treestore.Publisher.publishIfDirty / encoder.Serialize).
//
// The loop runs OUTSIDE p.mu so it doesn't extend Flush's polling
// window, and at most once per nudge (publishRoot fires a
// non-blocking send into cleanupNudge after each successful Save).
// Errors are logged and discarded — a missed sweep is recovered on
// the next nudge. RemoveRootObjects (keepLast=1) decrements rc
// throughout the previous Root's tree; RemoveObjects then deletes
// every CXDS entry whose rc reached zero AND isn't currently in
// the LRU cache.
func (p *Publisher) runCleanupLoop() {
	defer close(p.cleanupDone)
	// Periodic forced sweep — catches orphans (rc==0 entries not in
	// the LRU cache) that the per-publish nudge missed. Per-publish
	// cleanup can leave residue when DelRoot's rc-decrement walk
	// aborts mid-tree (a missing hash short-circuits the walk; every
	// undecremented sibling stays at rc≥1). Those orphans are
	// invisible to the rc==0 sweep, but a subsequent publish
	// republishing the same hashes can drive rc to zero, at which
	// point only an unconditional sweep collects them. The interval
	// is intentionally long — the per-publish path remains the fast
	// case; this is the backstop, not the steady-state sweeper.
	t := time.NewTicker(cleanupForceInterval)
	defer t.Stop()
	// Nudges are paced by the cost of the previous sweep (see
	// cleanupPacer): a sweep walks the whole object store in one bbolt
	// write transaction, so on a large store a nudge per publish
	// (every 12 s for the visor's telemetry feed) kept the visor at 80%
	// of its CPU in IterateDel over a 2.9 GB file (2026-09-10).
	var pacer cleanupPacer
	var wait *time.Timer
	var waitC <-chan time.Time
	sweep := func() {
		start := time.Now()
		p.runCleanup()
		pacer.ran(start, time.Since(start))
		if wait != nil {
			wait.Stop()
			wait, waitC = nil, nil
		}
	}
	for {
		select {
		case <-p.done:
			// One last sweep to catch the final publish.
			p.runCleanup()
			return
		case <-p.cleanupNudge:
			if d := pacer.holdFor(time.Now()); d > 0 {
				if wait == nil {
					wait = time.NewTimer(d)
					waitC = wait.C
				}
				continue
			}
			sweep()
		case <-waitC:
			sweep()
		case <-t.C:
			sweep()
		}
	}
}

// cleanupForceInterval is how often the publisher's cleanup loop
// runs an unconditional sweep even without a publish nudge. 10 min
// is well below the timescale on which production leaks were
// observed (~hours-to-days) and well above any sane publish tick
// (60s for TPD's publishers), so it never piles up on top of a
// nudge-driven cleanup that just ran.
const cleanupForceInterval = 10 * time.Minute

func (p *Publisher) runCleanup() {
	c := p.cxoNode.Container()
	if err := cxoutils.RemoveRootObjects(c, p.keepRoots); err != nil {
		p.log.WithError(err).Debug("treestore: RemoveRootObjects failed; will retry next publish")
	}
	if err := cxoutils.RemoveObjects(c); err != nil {
		p.log.WithError(err).Debug("treestore: RemoveObjects failed; will retry next publish")
	}
}

// markDirty notes that the in-memory tree has unpublished changes
// and nudges the publish loop. Must be called with p.mu held.
//
// Bumps dirtyGen so the publish loop can detect mutations that
// landed between snapshot and publishRoot completion. The publish
// loop only clears dirty + promotes freshSubs when its captured
// generation still matches; otherwise the next tick re-publishes
// the new state.
func (p *Publisher) markDirty() {
	p.dirty = true
	p.dirtyGen++
	select {
	case p.wakeup <- struct{}{}:
	default:
	}
}

// runLoop is the dedicated publish goroutine. It coalesces
// mutations within batchWindow and writes one Root per batch.
func (p *Publisher) runLoop() {
	// Quiet-feed keepalive: check twice per interval so a "no publish for
	// heartbeatInterval" condition is caught and republished comfortably
	// inside the CXO idle watchdog (90s). Only feeds that have gone silent
	// pay it; busy feeds publish via the dirty path and reset the clock.
	hb := time.NewTicker(heartbeatInterval / 2)
	defer hb.Stop()
	var retry <-chan time.Time
	pause := publishRetryMin
	publish := func() {
		if retry = nil; p.publishIfDirtyLogged() {
			pause = publishRetryMin
			return
		}
		retry, pause = time.After(pause), min(2*pause, publishRetryMax)
	}
	for {
		select {
		case <-p.done:
			// Final publish attempt to flush any in-flight dirty
			// state (Close already flushed but be defensive).
			if err := p.publishIfDirty(); err != nil {
				p.log.WithError(err).Debug("treestore: final flush on shutdown failed")
			}
			return
		case <-hb.C:
			// Re-publish the current Root if nothing has published for a
			// full interval, so subscribers keep seeing an inbound Root and
			// don't re-dial. Skip until the first real publish so we never
			// emit an empty startup Root.
			if p.heartbeatDue() {
				if err := p.publishHeartbeat(); err != nil {
					p.log.WithError(err).Debug("treestore: heartbeat republish failed")
				}
			}
		case <-p.wakeup:
			// Coalesce: wait the batch window, then publish.
			timer := time.NewTimer(p.coalesceWait())
			select {
			case <-timer.C:
			case <-p.done:
				timer.Stop()
				if err := p.publishIfDirty(); err != nil {
					p.log.WithError(err).Debug("treestore: final flush on shutdown failed")
				}
				return
			}
			publish()
		case <-retry:
			publish()
		}
	}
}

// A publish that failed is tried again after a pause between these.
const (
	publishRetryMin = time.Second
	publishRetryMax = time.Minute
)

func (p *Publisher) publishIfDirtyLogged() bool {
	err := p.publishIfDirty()
	if err != nil {
		p.log.WithError(err).Warn("treestore: publish failed, will retry")
	}
	return err == nil
}

// coalesceWait is how long runLoop waits after a wakeup before publishing.
// With leadingEdge it is only what remains of the window since the last
// publish, so the publish rate stays at most one per window.
func (p *Publisher) coalesceWait() time.Duration {
	if !p.leadingEdge {
		return p.batchWindow
	}
	last := p.lastPublishNs.Load()
	if last == 0 {
		return 0
	}
	return max(p.batchWindow-time.Since(time.Unix(0, last)), 0)
}

// heartbeatDue reports whether a quiet feed should republish. With no conn it
// should not: that only climbs the Root seq, past what peers could give back.
func (p *Publisher) heartbeatDue() bool {
	last := p.lastPublishNs.Load()
	return last != 0 && time.Since(time.Unix(0, last)) >= heartbeatInterval &&
		p.cxoNode.Stats().ActiveConnections > 0
}

func (p *Publisher) doPublish(force bool) error {
	// Decouple the in-memory snapshot phase from the CXO encode /
	// bbolt-write phase. Holding p.mu through publishRoot was the
	// original bug: encodeNode + Cache.WithBatch can take many
	// seconds when the shared CXDS bbolt is contended, and during
	// that window every Put / Delete / PrunePrefix on this publisher
	// blocks. The downstream effect under heavy contention is that
	// the publish loop's own heartbeats stall, peer subscribers see
	// the publisher as stale, and the group falls silent until
	// someone restarts a visor.
	//
	// New shape:
	//  1. Lock; if !dirty, exit. Otherwise clone the tree and
	//     capture dirtyGen as a watermark. Unlock.
	//  2. publishRoot runs against the snapshot with p.mu released.
	//     encodeNode walks immutable copies; concurrent Put / Delete
	//     mutate the LIVE tree without contending on the snapshot.
	//  3. Re-lock. If dirtyGen still equals the snapshot watermark,
	//     no mutation landed during the publish, so it's safe to
	//     clear dirty and promote freshSubs into the live tree's
	//     encode-cache (path-keyed walk). If dirtyGen drifted, leave
	//     dirty set — the next tick re-publishes the new state — and
	//     drop freshSubs to avoid pinning the live tree to a hash
	//     that no longer matches its content.
	p.mu.Lock()
	if !force && !p.dirty {
		p.mu.Unlock()
		return nil
	}
	snapshot := cloneMemNode(p.root)
	gen := p.dirtyGen
	p.mu.Unlock()

	freshSubs, err := p.publishRoot(snapshot)
	if err != nil {
		return err
	}

	p.mu.Lock()
	// Promote freshSubs into the LIVE tree by path so the next publish
	// can skip the encode walk for unchanged subtrees. This is done
	// PER-SUBTREE: a freshSub is promoted only if the live node's mutSeq
	// still equals the snapshot's, i.e. that specific subtree wasn't
	// re-mutated during the publish. The previous all-or-nothing gate
	// (promote everything iff p.dirtyGen == gen) discarded the entire
	// promotion whenever a single Put landed anywhere during the
	// multi-second encode — so under sustained churn the cache never
	// persisted and every publish re-serialized nearly the whole tree.
	// A subtree that WAS re-mutated has a bumped mutSeq (and cleared
	// cached via invalidatePath), so skipping its promotion is correct:
	// the next publish re-encodes it against the new state.
	for _, fs := range freshSubs {
		n := walkLivePath(p.root, fs.path)
		if n == nil {
			// Path was concurrently removed — the subtree is gone,
			// nothing to cache.
			continue
		}
		if n.mutSeq != fs.mutSeq {
			// Re-mutated during the publish: the encoded hash reflects
			// stale content. Leave cached=false so it re-encodes next tick.
			// An evicted node reads its untouched leaves from this encode
			// now, since the Root that held the older one is about to go.
			if n.evictedFrom != (skycipher.SHA256{}) {
				n.evictedFrom = fs.hash
			}
			continue
		}
		n.cached = true
		n.pubHash = fs.hash
		if p.dropLeaves {
			evict(n, fs.hash)
		}
	}
	p.foldToBudget()
	if p.dirtyGen == gen {
		// No mutation landed during the publish — the live tree now
		// matches what we just published, so it's clean.
		p.dirty = false
	}
	// If dirtyGen != gen a Put / Delete landed during publish; leave
	// dirty set so runLoop republishes the new state on the next tick.
	p.mu.Unlock()
	p.lastPublishNs.Store(time.Now().UnixNano())
	return nil
}

// publishIfDirty publishes the current Root only when there are
// unpublished changes — the batch-window path driven by markDirty.
func (p *Publisher) publishIfDirty() error { return p.doPublish(false) }

// publishHeartbeat re-publishes the current Root even when the tree is
// clean, so subscribers on a quiet/static feed receive an inbound Root
// within the CXO idle-watchdog window (see heartbeatInterval) and keep
// their connection instead of tearing it down and re-dialing (a full
// noise+PQ handshake). Cheap: the encode-cache makes an unchanged tree a
// warm shallow walk with no re-serialize, and a feed with real changes
// publishes via publishIfDirty and resets the heartbeat clock, so busy
// feeds never reach here.
func (p *Publisher) publishHeartbeat() error { return p.doPublish(true) }

// walkLivePath returns the memNode at the given path in n, or nil if
// the path no longer exists or hits a leaf instead of a sub-tree at
// an intermediate segment. Used by publishIfDirty to find the
// counterpart of a freshSub (path, hash) in the live tree after
// publishRoot returns.
func walkLivePath(n *memNode, path []string) *memNode {
	for _, seg := range path {
		if n == nil {
			return nil
		}
		next, ok := n.subs[seg]
		if !ok {
			return nil
		}
		n = next
	}
	return n
}

// cloneMemNode returns a deep copy of n. Sub-tree structure (maps
// and *memNode pointers) is freshly allocated so the snapshot is
// independent of subsequent mutations on the original tree. Leaf
// byte slices are SHARED with the original — they are immutable
// post-Put (each Put copies its value before insertion, then never
// mutates in place), so sharing is safe and avoids an allocation
// per leaf during the snapshot. The pubHash / cached fields are
// copied so encodeNode's fast-path-on-cached behavior carries over
// to the snapshot.
//
// Cost: O(N) pointer + small-map allocations across the tree, no
// I/O, no leaf copying. For chat-workload trees (< 10 levels, < 1k
// leaves) this is sub-millisecond.
func cloneMemNode(n *memNode) *memNode {
	if n == nil {
		return nil
	}
	if n.folded {
		c := *n
		return &c
	}
	out := &memNode{
		leaves:      make(map[string][]byte, len(n.leaves)),
		subs:        make(map[string]*memNode, len(n.subs)),
		pubHash:     n.pubHash,
		cached:      n.cached,
		mutSeq:      n.mutSeq,
		evictedFrom: n.evictedFrom,
		touched:     n.touched,
	}
	// share immutable leaf byte slice
	maps.Copy(out.leaves, n.leaves)
	for k, sub := range n.subs {
		out.subs[k] = cloneMemNode(sub)
	}
	return out
}

// publishRoot encodes the given in-memory tree as CXO objects and
// saves the resulting Root under the feed's PK. Returns the list of
// freshly-encoded subtree (path, hash) pairs so the caller can
// promote them into the LIVE tree's encode-cache after re-checking
// the dirty-generation watermark.
//
// IMPORTANT: this function does NOT touch the publisher mutex. The
// caller (publishIfDirty) takes a snapshot of the live tree under
// p.mu, releases the lock, and passes the snapshot here. encodeNode
// walks immutable copies; concurrent Put / Delete on the live tree
// don't contend with this work.
//
// The encode+save sequence runs inside a single CXDS batch
// transaction (Cache.WithBatch). Every Set/Inc that fires during the
// tree walk and the subsequent Container.Save reference-walk shares
// one bbolt writer tx, collapsing what was previously N per-leaf
// commits into one — the dominant cost on the publisher's hot path,
// especially for the stats publisher whose new-leaf rate scales with
// the sample-interval mirror writes. The IdxDB tx that Container.Save
// opens for the root metadata write is unrelated (separate bbolt
// file) and remains its own transaction.
//
// Two publishers on the same node still serialize at bbolt's writer
// mutex during the WithBatch body. This patch doesn't change that;
// it just stops the contention from cascading into p.mu and
// blocking Put / Delete on the publisher whose batch is queued.
func (p *Publisher) publishRoot(root *memNode) ([]freshSub, error) {
	c := p.cxoNode.Container()

	skyfromCipher := skycipher.SecKey(p.sk)

	up, err := c.Unpack(skyfromCipher, Registry)
	if err != nil {
		return nil, fmt.Errorf("treestore unpack: %w", err)
	}
	defer up.Close() //nolint:errcheck

	// Build the root TreeNode bottom-up. encodeNode writes leaf
	// objects and TreeEntries via up.Add, returning an unsaved
	// TreeNode value that we then wrap in a Dynamic for Root.Refs.
	// freshSubs collects every sub-tree we just freshly encoded so the
	// caller can promote them into the LIVE tree's encode-cache after
	// Save succeeds AND the dirty-generation watermark hasn't drifted.
	// Promotion happens in publishIfDirty, never here, otherwise an
	// aborted publish would leave the cache pointing at hashes that
	// up.Close has rolled back.
	var (
		freshSubs []freshSub
		rootNode  TreeNode
		r         *registry.Root
	)

	// attempt runs one full encode+save inside a single CXDS batch.
	// It's a closure so publishRoot can run it twice: if the first
	// attempt hits an object that was evicted from the local CXDS while
	// its hash was still pinned in the encode-cache, we drop the whole
	// encode-cache on the snapshot and re-encode from in-memory content
	// (re-serializing + re-Adding every object, re-saving the evicted
	// one) and retry once. freshSubs is reset at the start of each
	// attempt because encodeNode APPENDS to it.
	attempt := func() error {
		freshSubs = nil
		return c.Cache.WithBatch(func() error {
			var err error
			rootNode, err = encodeNode(up, root, nil, &freshSubs)
			if err != nil {
				return err
			}

			rootSchema, err := Registry.SchemaByName("cxo.treestore.TreeNode")
			if err != nil {
				return err
			}

			var rootDyn registry.Dynamic
			if err := rootDyn.SetValue(up, &rootNode); err != nil {
				return err
			}
			rootDyn.Schema = rootSchema.Reference()

			nonce := c.ActiveHead(skycipher.PubKey(p.pk))
			if nonce == 0 {
				nonce = 1 // CXO requires a non-zero nonce
			}

			r = &registry.Root{
				Pub:   skycipher.PubKey(p.pk),
				Nonce: nonce,
				Reg:   Registry.Reference(),
				Refs:  []registry.Dynamic{rootDyn},
			}

			return c.Save(up, r)
		})
	}

	err = attempt()
	if err != nil && isMissingObject(err) {
		// A cached sub-node's object was evicted from the local CXDS
		// (refcount GC / prune / crash-restart residue) while its hash
		// stayed pinned in the encode-cache. encodeNode's fast path
		// reused that stale pubHash without re-serializing, and
		// Container.Save's reference walk then failed to find the
		// object to bump its rc. Left unhandled this freezes the
		// published Root forever — every subsequent republish re-hits
		// the same missing object. Self-heal: drop the encode-cache on
		// the whole snapshot (a clone — safe to mutate) and re-encode
		// from in-memory content, which re-serializes and re-Adds every
		// object and so re-saves the evicted one, then retry once. If
		// the retry still errors the feed is genuinely broken.
		p.log.WithError(err).Warn("treestore: republish hit an evicted cached object — clearing encode cache and re-encoding")
		clearEncodeCache(root)
		err = attempt()
	}
	if err != nil {
		// Record the standing failure for live introspection. `skywire
		// cli visor state --jq '.cxo'` reads this back (err msg, concrete
		// %T type, and the isMissingObject verdict) so a frozen feed is a
		// query against the running visor — locally or --via dmsg://<pk>
		// against any fleet node — instead of waiting for a log line to
		// fire and catching it in a grep window. Supersedes the #4102
		// log-only diagnostic.
		p.recordPublishErr(err)
		// Wrap with which-operation context so a future freeze
		// self-localizes in the log. isMissingObject still matches through
		// the %w wrap (errors.Is + a lowercase "not found" substring both
		// see the wrapped sentinel), and the self-heal check above runs on
		// the unwrapped attempt() error, so this wrapping changes nothing
		// about the retry decision — it only annotates the terminal error.
		return nil, fmt.Errorf("treestore encode/save: %w", err)
	}
	// Success: clear any standing error so PublishState().Frozen falls
	// back to false the moment the feed recovers.
	p.clearPublishErr()
	p.cxoNode.Publish(r)
	p.lastRoot.Store(r)
	if h := p.publishHook.Load(); h != nil {
		(*h)(r)
	}

	// Nudge the cleanup goroutine. Non-blocking: if cleanup is already
	// running or pending, we don't need to enqueue another. The cleanup
	// runs outside the publisher mutex so it doesn't extend Flush's
	// polling window.
	select {
	case p.cleanupNudge <- struct{}{}:
	default:
	}
	return freshSubs, nil
}

// isMissingObject reports whether err signals that a referenced CXO
// object was not found in the local store — the signature of a cached
// pubHash pointing at an object that has since been evicted. It checks
// the typed sentinels from both the data and registry layers plus a
// lowercase "not found" substring, mirroring the detection precedent in
// skyobject/lastroot_missing_cxds_test.go.
func isMissingObject(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, data.ErrNotFound) ||
		errors.Is(err, registry.ErrNotFound) ||
		strings.Contains(strings.ToLower(err.Error()), "not found")
}

// clearEncodeCache recursively drops the per-memNode encode cache on n
// and every descendant (cached=false, pubHash zeroed) so the next
// encodeNode walk takes the slow path everywhere — re-serializing and
// re-Adding every object. It is only ever called on the publish
// SNAPSHOT (a clone produced by cloneMemNode), so mutating it cannot
// disturb the live tree or its cache; the on-success freshSubs
// promotion in doPublish is unaffected.
func clearEncodeCache(n *memNode) {
	if n == nil || n.folded {
		return
	}
	n.cached = false
	n.pubHash = skycipher.SHA256{}
	for _, sub := range n.subs {
		clearEncodeCache(sub)
	}
}

// freshSub records a sub-tree whose TreeNode was freshly serialized
// during the current publishRoot call. After Save succeeds AND
// publishIfDirty confirms the dirty-generation watermark hasn't
// drifted, the publisher walks the LIVE tree by path and promotes
// each into the per-memNode encode-cache so the next publish can
// skip both the recursive walk and the encoder.Serialize /
// Cache.Set chain for any subtree that has not been mutated since.
//
// Path-keyed (rather than pointer-keyed) so the snapshot the encode
// walks against can be discarded after publishRoot returns and the
// cache state still lands on the live tree. The walk is O(depth)
// per freshSub; for chat-message trees that's < 10 levels and
// trivially fast.
type freshSub struct {
	path []string
	hash skycipher.SHA256
	// mutSeq is the snapshot subtree's mutSeq at encode time. Promotion
	// re-caches this subtree in the live tree only if the live node's
	// mutSeq still equals this — i.e. it wasn't re-mutated during the
	// publish. See memNode.mutSeq.
	mutSeq uint64
}

// encodeNode walks a memNode and produces a TreeNode whose Children
// Refs contains TreeEntries for every leaf and sub-node, sorted by
// name for deterministic encoding. path tracks the segments from the
// root to n; freshSubs records (path, hash) for every sub-tree this
// call freshly serialized so the caller can later promote them into
// the LIVE tree's encode-cache by path.
//
// For each sub-node it consults memNode.cached: if the sub-node has
// not been mutated since its last successful publish, encodeNode
// reuses the cached pubHash directly in the parent's TreeEntry
// without recursing or re-serializing. Container.Save's reference
// walk then increments the rc on the cached hash without descending
// into it (skyobject/unpack.go:156-167), so the underlying CXO
// objects stay alive across publishes as long as each successive
// Root references the same hash. Mutated sub-trees are re-encoded
// via the slow path and recorded in freshSubs.
func encodeNode(up registry.Pack, n *memNode, path []string, freshSubs *[]freshSub) (TreeNode, error) {
	var node TreeNode
	if err := fillEvicted(up, n); err != nil {
		return node, err
	}

	names := sortedNames(n)
	if len(names) == 0 {
		return node, nil
	}

	entries := make([]any, 0, len(names))
	for _, name := range names {
		entry := TreeEntry{Name: name}
		if leaf, ok := n.leaves[name]; ok {
			entry.Leaf = append([]byte(nil), leaf...)
		} else if sub, ok := n.subs[name]; ok {
			if sub.cached || sub.folded {
				// Fast path: subtree unchanged since last publish.
				entry.Sub = registry.Ref{Hash: sub.pubHash}
			} else {
				// Build the child's path by appending `name` to the
				// parent's path. Allocate a fresh slice per recursion
				// so the caller's freshSubs entries don't alias each
				// other through a shared backing array.
				childPath := make([]string, len(path)+1)
				copy(childPath, path)
				childPath[len(path)] = name

				subNode, err := encodeNode(up, sub, childPath, freshSubs)
				if err != nil {
					return TreeNode{}, err
				}
				if err := entry.Sub.SetValue(up, &subNode); err != nil {
					return TreeNode{}, err
				}
				*freshSubs = append(*freshSubs, freshSub{path: childPath, hash: entry.Sub.Hash, mutSeq: sub.mutSeq})
			}
		} else {
			// Should not happen — memNode invariants keep names in
			// either leaves or subs but not neither.
			continue
		}
		entries = append(entries, entry)
	}

	if err := node.Children.AppendValues(up, entries...); err != nil {
		return TreeNode{}, err
	}
	return node, nil
}

// sortedNames returns the union of leaf and sub-node names at this
// level, sorted ascending.
func sortedNames(n *memNode) []string {
	names := make([]string, 0, len(n.leaves)+len(n.subs))
	for name := range n.leaves {
		names = append(names, name)
	}
	for name := range n.subs {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// putAt walks segs into root, creating sub-nodes as needed, and
// installs the leaf value at the final segment. Returns
// ErrPathConflict if the final segment is held by a sub-tree, or if
// any intermediate segment is held by a leaf.
//
// On a successful put, the encode-cache (memNode.cached) is cleared on
// every node along the touched path so the next publish re-encodes
// only the changed branch.
func putAt(root *memNode, segs []string, value []byte) error {
	cur := root
	chain := make([]*memNode, 0, len(segs))
	chain = append(chain, cur)
	mutated := false
	defer func() {
		if mutated {
			invalidatePath(chain)
		}
	}()
	for i, seg := range segs[:len(segs)-1] {
		if _, ok := cur.leaves[seg]; ok {
			return &PathConflictError{Path: joinSegs(segs[:i+1]), Existing: "leaf"}
		}
		next, ok := cur.subs[seg]
		if !ok {
			next = newMemNode()
			cur.subs[seg] = next
			// Creating a child structurally mutates the chain even if
			// a deeper conflict aborts the put — invalidate.
			mutated = true
		}
		cur = next
		chain = append(chain, cur)
	}
	last := segs[len(segs)-1]
	if _, ok := cur.subs[last]; ok {
		return &PathConflictError{Path: joinSegs(segs), Existing: "sub-tree"}
	}
	cur.leaves[last] = value
	mutated = true
	return nil
}

// getAt returns the leaf bytes at the given path, or (nil, false) if
// the path is absent or addresses a sub-tree.
func getAt(root *memNode, segs []string) ([]byte, bool) {
	cur := root
	for _, seg := range segs[:len(segs)-1] {
		next, ok := cur.subs[seg]
		if !ok {
			return nil, false
		}
		cur = next
	}
	v, ok := cur.leaves[segs[len(segs)-1]]
	return v, ok
}

// deleteAt removes the leaf at the given path. Empty parent
// sub-nodes left behind are pruned. Returns true if anything was
// removed.
func deleteAt(root *memNode, segs []string) bool {
	// Walk to the parent, recording the chain so we can prune empty
	// intermediates on the way back.
	chain := make([]*memNode, 0, len(segs))
	cur := root
	chain = append(chain, cur)
	for _, seg := range segs[:len(segs)-1] {
		next, ok := cur.subs[seg]
		if !ok {
			return false
		}
		cur = next
		chain = append(chain, cur)
	}
	last := segs[len(segs)-1]
	if _, ok := cur.leaves[last]; !ok {
		return false
	}
	delete(cur.leaves, last)
	// Prune empty intermediates upward (skip root at index 0).
	for i := len(chain) - 1; i >= 1; i-- {
		n := chain[i]
		if len(n.leaves) > 0 || len(n.subs) > 0 {
			break
		}
		parent := chain[i-1]
		delete(parent.subs, segs[i-1])
	}
	invalidatePath(chain)
	return true
}

// pruneAt removes the entire sub-tree (and any leaf at the same
// position) addressed by segs. Returns true if anything was removed.
func pruneAt(root *memNode, segs []string) bool {
	chain := make([]*memNode, 0, len(segs))
	parent := root
	chain = append(chain, parent)
	for _, seg := range segs[:len(segs)-1] {
		next, ok := parent.subs[seg]
		if !ok {
			return false
		}
		parent = next
		chain = append(chain, parent)
	}
	last := segs[len(segs)-1]
	_, hadLeaf := parent.leaves[last]
	_, hadSub := parent.subs[last]
	if !hadLeaf && !hadSub {
		return false
	}
	delete(parent.leaves, last)
	delete(parent.subs, last)
	invalidatePath(chain)
	return true
}

// invalidatePath clears the encode-cache flag on every node in chain
// and stamps each with a fresh mutSeq. Called by the mutators after any
// successful structural change so the next publish re-encodes the
// affected nodes (and re-uses cached hashes on every untouched sibling
// subtree). The single shared mutSeq bump per invalidation lets
// publishIfDirty tell, per subtree, whether it was touched during a
// publish (see memNode.mutSeq).
func invalidatePath(chain []*memNode) {
	gen := treeMutSeq.Add(1)
	for _, n := range chain {
		n.cached = false
		n.mutSeq = gen
	}
}

// walkLeaves visits every leaf at-or-under the given node, prefixing
// reported paths with the supplied path string.
// load, when set, supplies the leaves of an evicted node, and walkFolded
// walks a folded sub-tree from the store.
func walkLeaves(n *memNode, path string, fn func(string, []byte) bool, load func(*memNode) map[string][]byte, walkFolded func(*memNode, string, func(string, []byte) bool) bool) bool {
	var evicted map[string][]byte
	if n.evictedFrom != (skycipher.SHA256{}) && load != nil {
		evicted = load(n)
	}
	for _, name := range sortedNames(n) {
		if leaf, ok := n.leaves[name]; ok {
			if leaf == nil {
				if leaf, ok = evicted[name]; !ok {
					continue
				}
			}
			full := name
			if path != "" {
				full = path + "/" + name
			}
			cp := make([]byte, len(leaf))
			copy(cp, leaf)
			if !fn(full, cp) {
				return false
			}
			continue
		}
		if sub, ok := n.subs[name]; ok {
			full := name
			if path != "" {
				full = path + "/" + name
			}
			if sub.folded {
				if walkFolded != nil && !walkFolded(sub, full, fn) {
					return false
				}
				continue
			}
			if !walkLeaves(sub, full, fn, load, walkFolded) {
				return false
			}
		}
	}
	return true
}

// joinSegs is a private helper that joins segs without revalidating
// (the caller already validated via SplitPath upstream).
func joinSegs(segs []string) string {
	if len(segs) == 0 {
		return ""
	}
	out := segs[0]
	for _, s := range segs[1:] {
		out += "/" + s
	}
	return out
}

// PathConflictError is returned when a Put or Delete cannot proceed
// because the position is held by an entry of the wrong kind.
type PathConflictError struct {
	Path     string
	Existing string // "leaf" or "sub-tree"
}

func (e *PathConflictError) Error() string {
	return "treestore: path " + e.Path + " conflicts with existing " + e.Existing
}

// SetPublishHook registers fn to receive every Root this publisher
// publishes, heartbeats included, starting with the current one if any. It
// is how a consumer in the same process, one that shares this publisher's
// node, gets the feed a remote consumer would subscribe to. fn runs on the
// publish path and must not block. nil removes the hook.
func (p *Publisher) SetPublishHook(fn func(*registry.Root)) {
	if fn == nil {
		p.publishHook.Store(nil)
		return
	}
	p.publishHook.Store(&fn)
	if r := p.lastRoot.Load(); r != nil {
		fn(r)
	}
}

// sweepUnreachable opens a disk-backed store before its node starts, raises
// the reference counts a killed run left too low, and deletes the objects no
// stored Root reaches. Reference counts leak on long runs, and the startup
// compaction trusts them: one visor's stats store held six million
// unreachable objects in a 2.4 GB file. Freed pages are given back by the
// compaction when the store is opened next.
func sweepUnreachable(conf *skyobject.Config, log *logging.Logger) {
	if conf.InMemoryDB || conf.DataDir == "" {
		return
	}
	if log == nil {
		log = logging.MustGetLogger("cxo-treestore")
	}
	c, err := skyobject.NewContainer(conf)
	if err != nil {
		log.WithError(err).Warn("treestore-pub: could not open the store to sweep it")
		return
	}
	defer c.Close() //nolint:errcheck
	start := time.Now()
	// Before anything is pruned: a killed run left counts too low (#157).
	raised, err := cxoutils.RefcountsRaise(c)
	if raised > 0 {
		log.WithField("objects", raised).Warn("treestore-pub: raised reference counts a killed run left too low")
	}
	if err != nil {
		log.WithError(err).Warn("treestore-pub: store has Roots it cannot walk in full")
	}
	removed, volume, err := cxoutils.RemoveUnreachable(c)
	if err != nil {
		log.WithError(err).Warn("treestore-pub: store sweep skipped")
		return
	}
	if removed > 0 {
		log.WithField("objects", removed).WithField("bytes", volume).WithField("took", time.Since(start)).
			Info("treestore-pub: removed objects no stored Root reaches")
	}
}

// PeerAddr returns the remote address of the feed's live conn to peerPK.
func (p *Publisher) PeerAddr(peerPK cipher.PubKey) (net.Addr, bool) {
	if p.cxoNode == nil || p.cxoNode.DMSG() == nil {
		return nil, false
	}
	return p.cxoNode.DMSG().PeerAddr(peerPK)
}

// DropPeer closes the feed's conn to peerPK, so the next AnnounceTo dials it
// again.
func (p *Publisher) DropPeer(peerPK cipher.PubKey) {
	if p.cxoNode != nil && p.cxoNode.DMSG() != nil {
		p.cxoNode.DMSG().Drop(peerPK)
	}
}
