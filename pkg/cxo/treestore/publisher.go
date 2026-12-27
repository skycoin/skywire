// Package treestore pkg/cxo/treestore/publisher.go c2-net-cxo
//
// CXO publisher. Puts and Deletes change an in-memory tree that is saved as a new Root after
// a debounce. Unchanged subtrees keep their hashes, so only the changed path is resent.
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

// Publisher is a hierarchical CXO publisher whose in-memory tree is authoritative. Put and
// Delete are concurrency safe, and one goroutine publishes a consistent snapshot.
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

	// dirtyGen counts mutations. If it still matches the snapshot after publishRoot, dirty is
	// cleared and freshSubs are cached, otherwise the next tick publishes again.
	dirtyGen uint64

	// lastPublishNs is the time of the last successful publish. The heartbeat republishes when
	// it is older than heartbeatInterval, so subscribers do not re-dial quiet feeds.
	lastPublishNs atomic.Int64

	// errMu guards the last publish error fields. It is separate from mu so PublishState never
	// waits on the publish loop. A cleared transient error leaves them empty.
	errMu          sync.Mutex
	lastErrMsg     string
	lastErrType    string
	lastErrMissing bool
	lastErrNs      int64

	// allow gates which subscriber PKs may connect, and a nil set allows all. NewWithDMSG wires
	// it into OnSubscribeRemote before NewNode, so there is no unguarded window.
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

// memNode mirrors a TreeNode in memory. Children are sorted by name when encoding, so
// unchanged subtrees keep stable hashes.
type memNode struct {
	leaves map[string][]byte   // name → leaf value bytes (nil = not a leaf)
	subs   map[string]*memNode // name → child node (nil = not a sub-tree)

	// pubHash is the last published hash. While cached it is reused without re-encoding, and
	// Save's walk keeps its objects alive. Any mutation below clears cached up to the root.
	pubHash skycipher.SHA256
	cached  bool

	// mutSeq changes on each invalidation of this node, so only subtrees untouched during a
	// publish are cached again. All-or-nothing promotion never cached under churn.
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

// treeMutSeq is the process wide source of memNode.mutSeq. Values are only compared to the
// same node's earlier value, so sharing it is safe.
var treeMutSeq atomic.Uint64

func newMemNode() *memNode {
	return &memNode{
		leaves: make(map[string][]byte),
		subs:   make(map[string]*memNode),
	}
}

// Config bundles publisher tunables. Zero values use defaults.
type Config struct {
	// BatchWindow is the wait after a mutation before publishing, to coalesce bursts. Zero or
	// less publishes at once, and the default is 1 second.
	BatchWindow time.Duration

	// LeadingEdge publishes the first change after a quiet BatchWindow at
	// once and coalesces only the changes that follow it, for chat feeds.
	LeadingEdge bool

	// Logger overrides the default tag-based logger.
	Logger *logging.Logger

	// SubscriberAllowlist limits who may subscribe, nil for all and empty for none. Users of New
	// must wire OnSubscribeRemote to AllowsSubscriber, which NewWithDMSG does.
	SubscriberAllowlist []cipher.PubKey

	// DropPublishedLeaves drops leaf bytes once published and reads them back from the store
	// when needed. It suits feeds with large settled sub-trees, such as one per day.
	DropPublishedLeaves bool

	// MemoryEntries, if positive, bounds published entries in memory by folding the least
	// recently used sub-trees into their hash. It implies DropPublishedLeaves.
	MemoryEntries int

	// KeepRoots is how many newest Roots the sweep keeps, so slow subscribers can still fetch
	// them. Zero or less keeps one.
	KeepRoots int

	// sharedAllow is set by NewWithDMSG so the OnSubscribeRemote hook and the Publisher share
	// one allowState.
	sharedAllow *allowState
}

// PubConfig configures NewWithDMSG with the CXO node settings callers need.
type PubConfig struct {
	BatchWindow time.Duration   // see Config.BatchWindow
	LeadingEdge bool            // see Config.LeadingEdge
	Logger      *logging.Logger // see Config.Logger
	InMemoryDB  bool            // forwarded to skyobject.Config
	DataDir     string          // forwarded to skyobject.Config (ignored if InMemoryDB)
	// DmsgPort overrides the listener port, zero meaning cxotransport.DefaultCXOPort.
	// Publishers under one PK need distinct ports.
	DmsgPort uint16

	// SubscriberAllowlist, when non-nil, gates the OnSubscribeRemote
	// hook so only listed PKs may subscribe. See Config.SubscriberAllowlist.
	SubscriberAllowlist []cipher.PubKey

	// NoSyncCXDS opens CXDS and IdxDB with NoSync, cutting disk writes. A crash loses the last
	// batch, so use it only when the data is rebuilt from memory.
	NoSyncCXDS bool

	// DropPublishedLeaves, see Config.DropPublishedLeaves.
	DropPublishedLeaves bool

	// MemoryEntries, see Config.MemoryEntries.
	MemoryEntries int

	// KeepRoots, see Config.KeepRoots.
	KeepRoots int

	// FillParallel is how many objects of a feed are requested at once, zero meaning
	// skyobject.MaxFillingParallel.
	FillParallel int

	// Dial, when set, is how the node dials peers instead of a plain dmsg
	// dial (cxotransport.DMSGFactory.Dial).
	Dial func(ctx context.Context, addr dmsg.Addr) (net.Conn, error)
	// Redial, when set, is asked on each AnnounceTo about the live conn to the
	// peer; true closes it so the announce dials again.
	Redial func(ctx context.Context, peer cipher.PubKey, addr net.Addr) bool
}

// NewWithDMSG creates a CXO node on dmsgC and returns a Publisher that owns it, so Close
// releases both.
func NewWithDMSG(dmsgC *dmsg.Client, sk cipher.SecKey, conf PubConfig) (*Publisher, error) {
	cfg := node.NewConfig()
	// Bind the node identity to sk so the handshake PK matches the feed PK, or allowlists keyed
	// on the feed PK break.
	cfg.SecKey = skycipher.SecKey(sk)
	cfg.Config = skyobject.NewConfig()
	cfg.Config.InMemoryDB = conf.InMemoryDB
	cfg.Config.NoSyncCXDS = conf.NoSyncCXDS
	if conf.FillParallel > 0 {
		cfg.Config.MaxFillingParallel = conf.FillParallel
	}
	if conf.DataDir != "" {
		cfg.Config.DataDir = conf.DataDir
	}
	// DMSG only, so disable the default TCP, UDP and RPC listeners, whose fixed ports collide
	// between Publishers in one process.
	cfg.TCP.Listen = ""
	cfg.UDP.Listen = ""
	cfg.RPC = ""

	// Build allowState before NewNode so the hook sees live state and SetAllowlist can close
	// the gate later without a restart.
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

// NewWithTCP is NewWithDMSG over the node's own TCP, for dmsg free use. Each feed in a
// process needs its own listenAddr, and the Publisher owns the node.
func NewWithTCP(listenAddr string, sk cipher.SecKey, conf PubConfig) (*Publisher, error) {
	cfg := node.NewConfig()
	// Bind the node identity to sk so peers see the feed PK, which the allowlist keys on.
	cfg.SecKey = skycipher.SecKey(sk)
	cfg.Config = skyobject.NewConfig()
	cfg.Config.InMemoryDB = conf.InMemoryDB
	cfg.Config.NoSyncCXDS = conf.NoSyncCXDS
	if conf.FillParallel > 0 {
		cfg.Config.MaxFillingParallel = conf.FillParallel
	}
	if conf.DataDir != "" {
		cfg.Config.DataDir = conf.DataDir
	}
	// Keep the TCP listener, disable UDP and RPC, and do not call EnableDMSG.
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

// New returns a Publisher on cxoNode, deriving the feed PK from sk, and starts publishing.
// Call Close to stop it.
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
	// Restore the tree from the last Root, or the next Put would publish a truncated tree that
	// subscribers see as deletes. On error start empty and warn.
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

// hydrateFromContainer rebuilds p.root from the feed's last Root, nil if none. It takes no
// lock, so it must run before the goroutines start.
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

// hydrateMemNode builds a memNode tree from a stored TreeNode. Missing sub-objects are
// skipped and listed in dropped. With drop, whole sub-trees stay evicted and published.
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
			// A missing sub-object drops only its subtree. Other decode errors are corruption, so abort.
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

// Subscriptions returns the conns where peer subscribes to this feed, in no order. There
// can be more than one, one dialed by each side.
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

// Node returns the CXO node so a Subscriber can be attached with NewSubscriberOnNode. Treat
// it as read only.
func (p *Publisher) Node() *node.Node {
	return p.cxoNode
}

// Stats returns the CXO node's publisher health, see node.PublisherStats.
func (p *Publisher) Stats() node.PublisherStats {
	return p.cxoNode.Stats()
}

// PublishState is a secrets free view of publish health for `skywire cli visor state` under
// .cxo, so a frozen feed can be spotted on a live visor.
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
	// Frozen is true when a publish error stands and the tree has unpublished changes, leaving
	// subscribers on a stale snapshot.
	Frozen bool `json:"frozen"`
}

// PublishState returns the current publish health. It is cheap and safe to call while the
// publish loop runs.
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

// SetAllowlist replaces the allowlist, nil for all and empty for none. A subscriber no
// longer listed loses its subscription at once.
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

// Denied returns refused subscribers, newest first. An unexpected PK means the service
// dials with a different CXO node identity than the one allowlisted.
func (p *Publisher) Denied() []DeniedSub {
	return p.allow.deniedList()
}

// AllowsSubscriber reports whether pk passes the gate. Users of New with their own node
// should call it from their OnSubscribeRemote hook.
func (p *Publisher) AllowsSubscriber(pk cipher.PubKey) bool {
	return p.allow.permits(pk)
}

// AnnounceTo opens or refreshes a conn to peerPK without subscribing, so that peer (such as
// TPD) subscribes back. It is idempotent and redials a dropped conn.
func (p *Publisher) AnnounceTo(ctx context.Context, peerPK cipher.PubKey) error {
	if peerPK == p.pk {
		// An in-process consumer takes Roots through SetPublishHook, so there is nobody to dial.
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

// Put stores value at path, creating sub-nodes. It returns ErrPathConflict if a leaf and a
// sub-tree collide, which needs a Delete first.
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

// PutOp is one path and value in a batched Put, where a nil Value deletes. A conflict stops
// the batch, keeping earlier ops.
type PutOp struct {
	Path  string
	Value []byte // nil = delete
}

// PutBatch applies ops under one lock and one markDirty. It stops at the first error,
// naming the op index, and keeps the ops already applied.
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

// Delete removes a leaf and prunes empty parents. A sub-tree path returns ErrPathIsSubtree,
// so use PrunePrefix for that.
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

// PrunePrefix removes every leaf at or under prefix, and the sub-tree. The empty prefix
// clears the whole tree.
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

// Walk calls fn for every leaf at or under prefix, sorted by path, until fn returns false.
// The values are copies and safe to keep.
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

// flushTimeout bounds Flush, because a publisher whose node or store is gone stays dirty
// forever, which would also hang Close.
const flushTimeout = 5 * time.Second

// heartbeatInterval is the republish period of a quiet feed. It must be below the 90s node
// idle watchdog and the 60s reconnectQuietThreshold, or conns get re-dialed.
const heartbeatInterval = 45 * time.Second

// Flush blocks until pending changes are published. It errors after flushTimeout, leaving
// them pending.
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

// Close flushes pending changes and stops the publish loop, and closes the node if the
// Publisher owns it. It is idempotent.
func (p *Publisher) Close() error {
	var firstErr error
	p.stopOnce.Do(func() {
		// Flush best effort, and only log a timeout, so an unpublishable tree cannot block Close.
		if err := p.Flush(); err != nil {
			p.log.WithError(err).Warn("treestore: close: flushing pending changes failed; closing anyway")
		}
		close(p.done)
		// Wait for the cleanup goroutine's final sweep.
		<-p.cleanupDone
		if p.ownsNode && p.cxoNode != nil {
			if err := p.cxoNode.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})
	return firstErr
}

// runCleanupLoop drops old Roots and deletes rc zero objects, since CXO never does and the
// heap would grow. It runs outside p.mu once per nudge, and only logs errors.
func (p *Publisher) runCleanupLoop() {
	defer close(p.cleanupDone)
	// A forced periodic sweep collects orphans the nudged sweep missed, such as after DelRoot
	// aborts mid tree on a missing hash.
	t := time.NewTicker(cleanupForceInterval)
	defer t.Stop()
	// Pace nudges by the last sweep's cost. A sweep walks the whole store in one bbolt write
	// tx, so sweeping every publish on a large store costs most of the CPU.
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

// cleanupForceInterval is how often an unconditional sweep runs, far longer than any
// publish tick.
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

// markDirty marks unpublished changes, bumps dirtyGen and nudges the publish loop. It must
// be called with p.mu held.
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
	// Check twice per interval so a quiet feed republishes well inside the 90s idle watchdog.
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
			// Republish the current Root after a quiet interval, but not before the first real publish,
			// to avoid an empty startup Root.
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

// coalesceWait is how long runLoop waits after a wakeup. With leadingEdge it is the rest of
// the window, so at most one publish per window.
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
	// Clone under p.mu, publish unlocked, then relock and clear dirty only if dirtyGen is
	// unchanged. Holding p.mu through publishRoot blocked every Put on a contended store.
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
	// Cache each freshSub in the live tree only if its mutSeq is unchanged. Gating on dirtyGen
	// for the whole tree never cached anything under churn.
	for _, fs := range freshSubs {
		n := walkLivePath(p.root, fs.path)
		if n == nil {
			// Path was concurrently removed — the subtree is gone,
			// nothing to cache.
			continue
		}
		if n.mutSeq != fs.mutSeq {
			// Re-mutated during publish, so leave cached=false. An evicted node takes its untouched
			// leaves from this encode, because the older Root is about to go.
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

// publishHeartbeat republishes a clean tree so subscribers keep their connection (see
// heartbeatInterval). The encode cache makes it cheap.
func (p *Publisher) publishHeartbeat() error { return p.doPublish(true) }

// walkLivePath returns the memNode at path, or nil if it is gone or a leaf is on the way.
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

// cloneMemNode copies the tree structure and cache fields. Leaf byte slices are shared,
// which is safe because they are never mutated after Put.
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

// publishRoot encodes a snapshot and saves a Root in one CXDS batch tx, returning freshSubs
// to promote. It must not take p.mu.
func (p *Publisher) publishRoot(root *memNode) ([]freshSub, error) {
	c := p.cxoNode.Container()

	skyfromCipher := skycipher.SecKey(p.sk)

	up, err := c.Unpack(skyfromCipher, Registry)
	if err != nil {
		return nil, fmt.Errorf("treestore unpack: %w", err)
	}
	defer up.Close() //nolint:errcheck

	// Encode bottom up. freshSubs are promoted only in publishIfDirty after Save succeeds, or
	// an aborted publish would cache hashes that up.Close rolled back.
	var (
		freshSubs []freshSub
		rootNode  TreeNode
		r         *registry.Root
	)

	// One encode and save in a CXDS batch, run again if a cached object was evicted. freshSubs
	// must be reset each time, since encodeNode appends to it.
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
		// A cached object was evicted from CXDS, which would fail every publish forever. Clear the
		// cache on the snapshot, re-encode to re-add the objects, and retry once.
		p.log.WithError(err).Warn("treestore: republish hit an evicted cached object — clearing encode cache and re-encoding")
		clearEncodeCache(root)
		err = attempt()
	}
	if err != nil {
		// Record the standing failure so `skywire cli visor state --jq '.cxo'` shows it on a live
		// visor.
		p.recordPublishErr(err)
		// Name the operation so a freeze is easy to find in logs. isMissingObject still matches
		// through %w.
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

	// Nudge cleanup without blocking. It runs outside the mutex so Flush is not delayed.
	select {
	case p.cleanupNudge <- struct{}{}:
	default:
	}
	return freshSubs, nil
}

// isMissingObject reports whether err means a referenced object is missing, by the typed
// sentinels or a "not found" substring.
func isMissingObject(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, data.ErrNotFound) ||
		errors.Is(err, registry.ErrNotFound) ||
		strings.Contains(strings.ToLower(err.Error()), "not found")
}

// clearEncodeCache drops the encode cache of n and below, forcing a full re-encode. Call it
// only on a snapshot clone, never the live tree.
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

// freshSub records a freshly serialized sub-tree, keyed by path so it can be cached on the
// live tree after the snapshot is gone.
type freshSub struct {
	path []string
	hash skycipher.SHA256
	// mutSeq is the snapshot subtree's mutSeq, and it is re-cached only if the live one still
	// matches. See memNode.mutSeq.
	mutSeq uint64
}

// encodeNode builds a TreeNode with children sorted by name. Cached sub-nodes reuse pubHash
// without recursion, and freshly encoded ones go into freshSubs.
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
				// Allocate a new slice for each child path so freshSubs entries do not share a backing array.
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

// putAt sets a leaf at segs, creating sub-nodes and clearing the encode cache on the path.
// It returns ErrPathConflict when a leaf and a sub-tree collide.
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

// deleteAt removes the leaf at the path, prunes empty parents, and reports whether
// anything was removed.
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

// invalidatePath clears cached and sets a new mutSeq on every node in chain. Mutators call
// it after any successful structural change.
func invalidatePath(chain []*memNode) {
	gen := treeMutSeq.Add(1)
	for _, n := range chain {
		n.cached = false
		n.mutSeq = gen
	}
}

// walkLeaves visits every leaf under the node with path prefixed. load supplies evicted
// leaves, and walkFolded walks folded sub-trees from the store.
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

// SetPublishHook registers fn for every Root, starting with the current one, for consumers
// in this process. fn must not block, and nil removes it.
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

// sweepUnreachable runs before the node starts on a disk store. It raises too low counts
// and deletes objects no Root reaches, since counts leak and compaction trusts them.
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
