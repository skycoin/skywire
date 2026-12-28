// Package cxoaggregate pkg/cxo/cxoaggregate/aggregate.go c3-net-discovery
//
// The shared service-side CXO fan-in engine, receive side of pkg/cxo/treestore. The
// service key is required, since a random node key makes visors refuse (#4571, #4168).
package cxoaggregate

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/node"
	cxotransport "github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
)

// ErrNoServiceKey is returned by New for a zero key, which would make node.NewNode mint
// a random one that every gated visor rejects (#4569).
var ErrNoServiceKey = errors.New("cxoaggregate: a service SecKey is required to bind the CXO node identity")

// ErrIdentityMismatch is returned by New if the node ID is not the SecKey's PK. It should
// be impossible, but would be invisible in logs and fatal to the feature.
var ErrIdentityMismatch = errors.New("cxoaggregate: CXO node identity does not match the configured service key")

// orphanGraceTicks is how many cleanup ticks a feed must have no conns before reclaim,
// about 4 minutes by default, to ride out a visor's dmsg reconnect.
const orphanGraceTicks = 2

// Options tunes the aggregator, with defaults for zero values. The service key and DMSG
// port are required arguments to New instead.
type Options struct {
	// ReconcileInterval is how often conns are re-scanned and subscribed. Defaults to 30s.
	ReconcileInterval time.Duration
	// CleanupInterval is how often old Roots, orphan feeds and freed objects are removed,
	// or the store grows without bound. Defaults to 2m.
	CleanupInterval time.Duration
	// MaxFillingTime caps how long a Root fill may stall without fetching an object. It
	// re-arms on every object, and defaults to 90s.
	MaxFillingTime time.Duration
	// MaxTotalFillTime caps one Root's total fill time. Zero keeps the node default (10m),
	// and a set value must exceed MaxFillingTime.
	MaxTotalFillTime time.Duration
	// Logger overrides the default tagged logger.
	Logger *logging.Logger
	// LogTag prefixes the engine's log lines. Defaults to "CXO aggregator".
	LogTag string
	// InMemoryDB and DataDir control CXO storage. The default is in-memory, because these
	// services keep their authoritative store elsewhere.
	InMemoryDB bool
	DataDir    string

	// Node is an existing CXO node to attach to, bound to the service key and listening on
	// the port. Storage options are then ignored and Close leaves it running.
	Node *node.Node

	// NodeConfig, when set, tunes the node config just before node.NewNode. It must not
	// change SecKey.
	NodeConfig func(cfg *node.Config)

	// OnRootReceived is called when a Root arrives, before filling. It runs on the node's
	// per-head event loop and must not block.
	OnRootReceived func(conn *node.Conn, r *registry.Root) error
	// OnRootFilled is the main dispatch hook, called once a Root and its objects have
	// replicated. A nil hook makes the aggregator a no-op, which is a caller bug.
	OnRootFilled func(r *registry.Root)
	// OnFillingBreaks is called when replicating a Root's objects fails.
	OnFillingBreaks func(r *registry.Root, reason error)
	// OnFeedReclaimed is called after an orphan feed is deleted, so a service can drop its
	// per-feed state.
	OnFeedReclaimed func(feed skycipher.PubKey)
}

// Core is the shared engine, one DMSG CXO node with a loop that subscribes each peer's
// feed and a cleanup loop.
type Core struct {
	cxoNode *node.Node
	// owned is false when the node was lent by the host (Options.Node).
	owned bool
	// localRoots counts Roots taken through Ingest.
	localRoots atomic.Uint64
	// closed makes the callbacks this Core added only pass the call on.
	closed atomic.Bool
	opts   Options
	log    *logging.Logger
	tag    string

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}

	// nudge triggers a reconcile ahead of the ticker. Buffered(1) coalesces connect bursts.
	nudge chan struct{}

	// orphanStrikes counts consecutive cleanup ticks a feed has had no
	// connected conn. Touched only from cleanup() (single goroutine).
	orphanStrikes map[skycipher.PubKey]int

	// subscribing holds the conns with a Subscribe in flight, so a pass never
	// starts a second one on the same conn; subSem caps how many run at once.
	subMu       sync.Mutex
	subscribing map[*node.Conn]struct{}
	subSem      chan struct{}

	// filled holds the newest filled Root per feed awaiting OnRootFilled, and
	// draining marks feeds whose drainer is running. Guarded by fillMu.
	fillMu   sync.Mutex
	filled   map[skycipher.PubKey]*registry.Root
	draining map[skycipher.PubKey]struct{}
}

// maxConcurrentSubscribes bounds the Subscribe requests in flight. Each can
// wait up to the node's ResponseTimeout (59 s) on a peer that never answers.
const maxConcurrentSubscribes = 64

// New builds the engine. sk must be the service key that gated visors allowlist (#4569),
// and dmsgPort must be the port visors announce to.
func New(dmsgC *dmsg.Client, sk cipher.SecKey, dmsgPort uint16, opts Options) (*Core, error) {
	if sk == (cipher.SecKey{}) {
		return nil, ErrNoServiceKey
	}
	wantPK, err := sk.PubKey()
	if err != nil {
		return nil, err
	}
	if dmsgPort == 0 {
		return nil, errors.New("cxoaggregate: a non-zero DMSG port is required")
	}
	if opts.ReconcileInterval <= 0 {
		opts.ReconcileInterval = 30 * time.Second
	}
	if opts.CleanupInterval <= 0 {
		opts.CleanupInterval = 2 * time.Minute
	}
	if opts.MaxFillingTime <= 0 {
		opts.MaxFillingTime = 90 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = logging.MustGetLogger("cxo-aggregator")
	}
	if opts.LogTag == "" {
		opts.LogTag = "CXO aggregator"
	}

	cxoNode, owned := opts.Node, false
	if cxoNode != nil {
		// Attach: the host already runs a node on this port under this key
		// (a visor that embeds the service publishes on the same port).
		if cipher.PubKey(cxoNode.ID()) != wantPK {
			return nil, ErrIdentityMismatch
		}
	} else {
		if dmsgC == nil {
			return nil, errors.New("cxoaggregate: a dmsg client is required")
		}
		if cxoNode, err = newNode(dmsgC, sk, wantPK, dmsgPort, opts); err != nil {
			return nil, err
		}
		owned = true
	}

	c := &Core{
		cxoNode:       cxoNode,
		owned:         owned,
		opts:          opts,
		log:           opts.Logger,
		tag:           opts.LogTag,
		done:          make(chan struct{}),
		nudge:         make(chan struct{}, 1),
		orphanStrikes: make(map[skycipher.PubKey]int),
		subscribing:   make(map[*node.Conn]struct{}),
		subSem:        make(chan struct{}, maxConcurrentSubscribes),
		filled:        make(map[skycipher.PubKey]*registry.Root),
		draining:      make(map[skycipher.PubKey]struct{}),
	}

	// Subscribe this conn as soon as it connects. An unsubscribed announce conn is idled out
	// after 90 s, so waiting behind a full pass would land on a dead conn.
	cxoNode.CallbacksChange(func(cfg *node.Config) { c.callbacksAdd(cfg, opts) })
	return c, nil
}

// callbacksAdd puts the aggregator's callbacks behind those of a lent node's host.
// After Close they only pass the call on.
func (c *Core) callbacksAdd(cfg *node.Config, opts Options) {
	onConnect, onRootReceived := cfg.OnConnect, cfg.OnRootReceived
	onRootFilled, onFillingBreaks := cfg.OnRootFilled, cfg.OnFillingBreaks
	cfg.OnConnect = func(conn *node.Conn) error {
		if onConnect != nil {
			if err := onConnect(conn); err != nil {
				return err
			}
		}
		if !c.closed.Load() {
			c.subscribe(conn)
		}
		return nil
	}
	if h := opts.OnRootReceived; h != nil {
		cfg.OnRootReceived = func(conn *node.Conn, r *registry.Root) error {
			if onRootReceived != nil {
				if err := onRootReceived(conn, r); err != nil {
					return err
				}
			}
			if c.closed.Load() {
				return nil
			}
			return h(conn, r)
		}
	}
	if h := opts.OnRootFilled; h != nil {
		cfg.OnRootFilled = func(n *node.Node, r *registry.Root) {
			if onRootFilled != nil {
				onRootFilled(n, r)
			}
			if !c.closed.Load() {
				c.queueFilled(r, h)
			}
		}
	}
	if h := opts.OnFillingBreaks; h != nil {
		cfg.OnFillingBreaks = func(n *node.Node, r *registry.Root, reason error) {
			if onFillingBreaks != nil {
				onFillingBreaks(n, r, reason)
			}
			if !c.closed.Load() {
				h(r, reason)
			}
		}
	}
}

// Ingest hands r to OnRootFilled. An embedding host must pass its own published Roots
// here, since a node never receives its own feed from a peer.
func (c *Core) Ingest(r *registry.Root) {
	c.localRoots.Add(1)
	if h := c.opts.OnRootFilled; h != nil {
		c.queueFilled(r, h)
	}
}

// Owned reports whether the aggregator built its node (false when the host
// lent it).
func (c *Core) Owned() bool { return c.owned }

// Node returns the underlying CXO node, for services that need the
// container, the DMSG transport or the connection set.
func (c *Core) Node() *node.Node { return c.cxoNode }

// Container returns the node's object container.
func (c *Core) Container() *skyobject.Container { return c.cxoNode.Container() }

// FeedPK returns the aggregator's own CXO node identity — by
// construction the service PK derived from the SecKey given to New.
func (c *Core) FeedPK() cipher.PubKey { return cipher.PubKey(c.cxoNode.ID()) }

// SubscribeConn subscribes to conn's peer feed now. Use it for one new visor, since a
// full reconcile costs a round trip per conn. Safe from any goroutine.
func (c *Core) SubscribeConn(conn *node.Conn) {
	if conn != nil {
		c.subscribe(conn)
	}
}

// Nudge requests an out-of-band reconcile. Non-blocking and coalescing;
// safe to call from any goroutine.
func (c *Core) Nudge() {
	select {
	case c.nudge <- struct{}{}:
	default:
	}
}

// Run starts the reconcile + cleanup loops. Returns immediately; the
// loops run until ctx is canceled or Close is called. Idempotent.
func (c *Core) Run(ctx context.Context) {
	c.mu.Lock()
	if c.cancel != nil {
		c.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	c.mu.Unlock()
	go c.loop(loopCtx)
}

// Close stops the loops and tears down the CXO node. Idempotent.
func (c *Core) Close() error {
	c.mu.Lock()
	c.closed.Store(true)
	cancel := c.cancel
	c.cancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
		<-c.done
	}
	if !c.owned {
		// A lent node belongs to the host and keeps running.
		return nil
	}
	return c.cxoNode.Close()
}

func (c *Core) loop(ctx context.Context) {
	defer close(c.done)
	t := time.NewTicker(c.opts.ReconcileInterval)
	defer t.Stop()
	ct := time.NewTicker(c.opts.CleanupInterval)
	defer ct.Stop()

	c.reconcile()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.reconcile()
		case <-ct.C:
			c.cleanup()
		case <-c.nudge:
			// A visor connected or a dial-back landed, so subscribe now instead of at the next tick.
			c.reconcile()
		}
	}
}

// reconcile subscribes every connected peer's own feed. Each Subscribe runs in its own
// goroutine, since one silent peer holds it up to 59 s and announce conns live 90 s.
func (c *Core) reconcile() {
	conns := c.cxoNode.Connections()
	started := 0
	for _, conn := range conns {
		if c.subscribe(conn) {
			started++
		}
	}
	c.log.WithField("conns", len(conns)).WithField("subscribes_started", started).
		Debug(c.tag + ": reconcile pass")
}

// subscribe starts a Subscribe to conn's peer feed unless one is running on
// that conn or it is already subscribed; it reports whether it started one.
func (c *Core) subscribe(conn *node.Conn) bool {
	peerPK := conn.PeerID()
	if peerPK == (skycipher.PubKey{}) {
		// Conn handshake hasn't completed; the next pass retries.
		return false
	}
	if alreadySubscribed(conn, peerPK) {
		return false
	}
	c.subMu.Lock()
	if _, busy := c.subscribing[conn]; busy {
		c.subMu.Unlock()
		return false
	}
	c.subscribing[conn] = struct{}{}
	c.subMu.Unlock()

	go func() {
		defer func() {
			c.subMu.Lock()
			delete(c.subscribing, conn)
			c.subMu.Unlock()
		}()
		c.subSem <- struct{}{}
		defer func() { <-c.subSem }()
		if err := conn.Subscribe(peerPK); err != nil {
			c.log.WithError(err).WithField("visor", cipher.PubKey(peerPK)).
				Debug(c.tag + ": Subscribe failed; will retry next reconcile")
			return
		}
		// Info, not Debug, because services do not run at debug level and this is the only sign
		// that registration over CXO works. It fires once per visor feed.
		c.log.WithField("visor", cipher.PubKey(peerPK)).
			Info(c.tag + ": subscribed to visor feed")
	}()
	return true
}

// alreadySubscribed reports whether conn is subscribed to feed. It must not walk the
// node's feeds, as Conn.Feeds cost TPD a fifth of its CPU.
func alreadySubscribed(conn *node.Conn, feed skycipher.PubKey) bool {
	return conn.Subscribed(feed)
}

// cleanup keeps only the latest Root per feed, reclaims orphan feeds and sweeps ownerless
// objects, or the store grows without bound.
func (c *Core) cleanup() {
	cont := c.cxoNode.Container()
	if err := cxoutils.RemoveRootObjects(cont, 1); err != nil {
		c.log.WithError(err).Debug(c.tag + ": RemoveRootObjects failed; will retry next tick")
	}
	c.reclaimOrphanFeeds(cont)
	if err := cxoutils.RemoveObjects(cont); err != nil {
		c.log.WithError(err).Debug(c.tag + ": RemoveObjects failed; will retry next tick")
	}
}

// reclaimOrphanFeeds deletes feeds with no conn for orphanGraceTicks. DelFeed drops the
// object refs to zero so the following RemoveObjects sweep frees them.
func (c *Core) reclaimOrphanFeeds(cont *skyobject.Container) {
	connected := make(map[skycipher.PubKey]struct{})
	for _, conn := range c.cxoNode.Connections() {
		if pk := conn.PeerID(); pk != (skycipher.PubKey{}) {
			connected[pk] = struct{}{}
		}
	}
	self := c.cxoNode.ID()
	for _, feed := range cont.Feeds() {
		if feed == self {
			// The node's own identity feed — never reclaim it.
			delete(c.orphanStrikes, feed)
			continue
		}
		if _, ok := connected[feed]; ok {
			// Live feed — clear any accumulated strikes.
			delete(c.orphanStrikes, feed)
			continue
		}
		c.orphanStrikes[feed]++
		if c.orphanStrikes[feed] < orphanGraceTicks {
			continue
		}
		delete(c.orphanStrikes, feed)
		if err := c.cxoNode.DontShare(feed); err != nil {
			c.log.WithError(err).WithField("visor", cipher.PubKey(feed)).
				Debug(c.tag + ": DontShare orphan feed failed; will retry next tick")
			continue
		}
		if err := cont.DelFeed(feed); err != nil {
			c.log.WithError(err).WithField("visor", cipher.PubKey(feed)).
				Debug(c.tag + ": DelFeed orphan feed failed; will retry next tick")
			continue
		}
		if h := c.opts.OnFeedReclaimed; h != nil {
			h(feed)
		}
		c.log.WithField("visor", cipher.PubKey(feed)).
			Debug(c.tag + ": reclaimed orphan feed (no connected conn)")
	}
}

// queueFilled queues a Root and returns at once, because blocking the fill loop stalls
// every OnConnect and Subscribe. Only the newest pending Root per feed is kept.
func (c *Core) queueFilled(r *registry.Root, apply func(*registry.Root)) {
	if r == nil {
		return
	}
	c.fillMu.Lock()
	c.filled[r.Pub] = r
	if _, running := c.draining[r.Pub]; running {
		c.fillMu.Unlock()
		return
	}
	c.draining[r.Pub] = struct{}{}
	c.fillMu.Unlock()
	go func() {
		for {
			c.fillMu.Lock()
			next, ok := c.filled[r.Pub]
			if !ok {
				delete(c.draining, r.Pub)
				c.fillMu.Unlock()
				return
			}
			delete(c.filled, r.Pub)
			c.fillMu.Unlock()
			apply(next)
		}
	}()
}

// newNode builds and starts the aggregator's own CXO node, bound to sk and
// listening on dmsgPort.
func newNode(dmsgC *dmsg.Client, sk cipher.SecKey, wantPK cipher.PubKey, dmsgPort uint16, opts Options) (*node.Node, error) {
	cfg := node.NewConfig()
	// Without the service key node.NewNode mints a random keypair that gated visors refuse.
	cfg.SecKey = skycipher.SecKey(sk)
	// Disable the default TCP and RPC listeners. Their fixed ports (:8870, :8871) collide
	// when a process has two Nodes (#4152).
	cfg.TCP.Listen = ""
	cfg.UDP.Listen = ""
	cfg.RPC = ""
	cfg.MaxFillingTime = opts.MaxFillingTime
	if opts.MaxTotalFillTime > 0 {
		cfg.MaxTotalFillTime = opts.MaxTotalFillTime
	}
	cfg.Config = skyobject.NewConfig()
	cfg.Config.InMemoryDB = opts.InMemoryDB || opts.DataDir == ""
	if opts.DataDir != "" {
		cfg.Config.DataDir = opts.DataDir
	}
	if opts.NodeConfig != nil {
		opts.NodeConfig(cfg)
		// Re-assert: the escape hatch must not be able to unbind the
		// identity, which is the one thing this constructor guarantees.
		cfg.SecKey = skycipher.SecKey(sk)
	}

	cxoNode, err := node.NewNode(cfg)
	if err != nil {
		return nil, err
	}
	// Assert the binding actually took. Cheap, and the failure it guards
	// is invisible in logs and fatal to the feature.
	if cipher.PubKey(cxoNode.ID()) != wantPK {
		_ = cxoNode.Close() //nolint:errcheck
		return nil, ErrIdentityMismatch
	}

	factory := cxotransport.NewDMSGFactory(dmsgcxo.Network{Client: dmsgC}, dmsgPort)
	if err := cxoNode.EnableDMSG(factory); err != nil {
		_ = cxoNode.Close() //nolint:errcheck
		return nil, err
	}
	return cxoNode, nil
}

// Stats is a point-in-time view of an aggregator, for introspection.
type Stats struct {
	// Owned is false when the node was lent by the host.
	Owned bool
	// Conns are the node's connections; Subscribed of them carry a
	// subscription to their peer's feed.
	Conns      int
	Subscribed int
	// Feeds held in the node's store.
	Feeds int
	// LocalRoots counts Roots taken through Ingest.
	LocalRoots uint64
	// Consumers are the services in this process taking registrations off
	// the system feeds, and Delivered counts what was handed to them.
	Consumers []string
	Delivered uint64
}

// Stats reports the aggregator's current state.
func (c *Core) Stats() Stats {
	s := Stats{Owned: c.owned, LocalRoots: c.localRoots.Load()}
	for _, conn := range c.cxoNode.Connections() {
		s.Conns++
		if pk := conn.PeerID(); pk != (skycipher.PubKey{}) && alreadySubscribed(conn, pk) {
			s.Subscribed++
		}
	}
	s.Feeds = len(c.cxoNode.Container().Feeds())
	return s
}
