// Package treestore pkg/cxo/treestore/subscriber.go c2-net-cxo
//
// CXO subscriber that dials the publisher over DMSG and keeps a path to bytes cache. Prefixes
// only limit what callers see, and SubConfig.SubtreeSkip stops fetching.
package treestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/encoder"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/node"
	cxotransport "github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// reconnectQuietThreshold is the silence after which the watchdog re-Connects, because a
// peer restart can kill the dmsg session unseen (issue #2713).
const reconnectQuietThreshold = 60 * time.Second

// reconnectWatchdogTick is the watchdog poll interval, half the quiet threshold.
const reconnectWatchdogTick = 30 * time.Second

// reconnectQuietMax caps the backed-off quiet threshold (see quietStreak).
const reconnectQuietMax = 15 * time.Minute

// reconnectConnectTimeout bounds a watchdog Connect so a hung dial cannot wedge it.
const reconnectConnectTimeout = 15 * time.Second

// A kicked re-Connect that fails is tried again after 1, 2 and 4 seconds,
// since the next tick acts only after the quiet threshold.
const (
	reconnectKickRetries   = 3
	reconnectKickRetryBase = time.Second
)

// Fill break kicks back off from fillBreakKickBase, doubling to fillBreakKickMax, so a feed
// that never fills does not flood the publisher with reconnects.
const (
	fillBreakKickBase = 2 * time.Second
	fillBreakKickMax  = reconnectQuietThreshold
)

// UpdateEvent is one leaf change, with a nil Value when the leaf was deleted.
type UpdateEvent struct {
	Path  string
	Value []byte // nil = deleted
}

// UpdateCallback gets the changes once per filled Root. It runs on the CXO filler goroutine,
// so it should not block.
type UpdateCallback func(changes []UpdateEvent)

// Subscriber connects to a TreeStore feed and exposes a path→value
// cache that mirrors the feed contents.
type Subscriber struct {
	log *logging.Logger

	cxoNode  *node.Node
	ownsNode bool // when true, Close releases the node; false = caller owns
	feedPK   cipher.PubKey

	mu    sync.RWMutex
	cache map[string][]byte
	// storeBacked keeps no cache: base is the last applied Root, read from
	// the store (see subscriber_stored.go). Guarded by mu.
	storeBacked bool
	base        *registry.Root
	// storedApplyMu orders handleRootFilledStored, so two fills of the feed
	// never diff from the same base.
	storedApplyMu sync.Mutex
	prefixes      []string // declared filter; empty = match all
	subtreeSkip   func(name string) bool
	callback      UpdateCallback
	onChange      func()
	// filled is set once a whole Root has been filled and walked. fillErr is
	// the last fill or walk failure since then. Both are guarded by mu.
	filled    bool
	fillErr   error
	onFillErr func(error)

	// rootObservedMu guards rootObservedSignal, so a reconnect that swaps the channel does not
	// race handleRootFilled closing it.
	rootObservedMu sync.Mutex
	// rootObservedSignal closes when a Root for feedPK is filled. ConnectAndWaitForRoot makes a
	// new one per attempt, so an old success cannot pass a reconnect.
	rootObservedSignal chan struct{}

	// lastUpdateNs is the time of the last handleRootFilled, read by the reconnect watchdog.
	// It is atomic because the CXO filler goroutine writes it.
	lastUpdateNs atomic.Int64

	// publisherPK is the last Connect target, nil until a Connect succeeds. The watchdog
	// re-Connects to it.
	publisherPK atomic.Pointer[cipher.PubKey]

	// publisherAddr is the last ConnectTCP address, nil until one succeeds. The watchdog prefers
	// it over publisherPK.
	publisherAddr atomic.Pointer[string]

	// reconnectMu guards reconnectStop and reconnectKick, which unrelated goroutines read. Hold
	// it only around the field access, never across a call.
	reconnectMu sync.Mutex
	// reconnectStop ends the watchdog when closed. Connect creates it and Close closes it once
	// through reconnectOnce.
	reconnectStop chan struct{}
	reconnectOnce sync.Once
	// reconnectStartOnce starts the watchdog only on the first successful Connect.
	reconnectStartOnce sync.Once
	// reconnectKick lets a fill break ask for an immediate re-Connect. It has capacity 1 so
	// repeated breaks coalesce.
	reconnectKick chan struct{}
	// fillBreakStreak and lastFillBreakKickNs back off break kicks so a feed that never fills
	// cannot loop reconnects. handleRootFilled resets the streak.
	fillBreakStreak     atomic.Int64
	lastFillBreakKickNs atomic.Int64
	// reconnectAttempts counts watchdog Connect attempts before the call, for tests.
	reconnectAttempts atomic.Int64
	// quietStreak counts silent reconnects with no Root. Each doubles the quiet threshold up to
	// reconnectQuietMax, so idle feeds are not re-dialed often.
	quietStreak atomic.Int64

	// cleanupNudge, cleanupStop and cleanupDone drive the CXDS sweep. They are set only when the
	// Subscriber owns its node, as otherwise the owner sweeps. See startCleanup.
	cleanupNudge chan struct{}
	cleanupStop  chan struct{}
	cleanupDone  chan struct{}

	closed   bool
	closing  atomic.Bool // closed, readable by callbacks without closeMu
	closeMu  sync.Mutex
	closeErr error
}

// SubConfig configures a Subscriber. All zero values are reasonable.
type SubConfig struct {
	Logger     *logging.Logger
	InMemoryDB bool
	DataDir    string

	// DmsgPort sets the listen and dial port, zero meaning cxotransport.DefaultCXOPort.
	// Subscribers on one visor need distinct ports.
	DmsgPort uint16

	// Dial, when set, is how Connect reaches the publisher instead of a
	// plain dmsg dial (cxotransport.DMSGFactory.Dial).
	Dial func(ctx context.Context, addr dmsg.Addr) (net.Conn, error)

	// SubtreeSkip names subtrees that are never fetched, by their own path
	// segment. NewSubscriber and NewSubscriberTCP use it.
	SubtreeSkip func(name string) bool

	// StoreBacked keeps no copy of the feed in memory, and Get and Walk read the store. The node
	// must keep at least two Roots of the feed.
	StoreBacked bool
}

// NewSubscriber creates a Subscriber for feedPK that owns its CXO node, which Close
// releases.
func NewSubscriber(dmsgC *dmsg.Client, feedPK cipher.PubKey, conf SubConfig) (*Subscriber, error) {
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("cxo-treestore-sub")
	}

	cfg := node.NewConfig()
	cfg.Config = skyobject.NewConfig()
	cfg.Config.InMemoryDB = conf.InMemoryDB
	if conf.DataDir != "" {
		cfg.Config.DataDir = conf.DataDir
	}
	// DMSG only, so disable the TCP, UDP and RPC listeners, whose fixed ports collide between
	// Subscribers in one process.
	cfg.TCP.Listen = ""
	cfg.UDP.Listen = ""
	cfg.RPC = ""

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

	s := &Subscriber{
		log:                conf.Logger,
		cxoNode:            cxoNode,
		ownsNode:           true,
		subtreeSkip:        conf.SubtreeSkip,
		feedPK:             feedPK,
		cache:              make(map[string][]byte),
		rootObservedSignal: make(chan struct{}),
	}

	// Use the synchronized Swap helpers, since changing Config() directly races the head
	// goroutine's onRootFilled reader.
	cxoNode.SwapOnRootFilled(func(_ *node.Node, r *registry.Root) {
		s.handleRootFilled(r)
	})
	cxoNode.SwapOnFillingBreaks(func(_ *node.Node, r *registry.Root, err error) {
		s.handleFillingBreaks(r, err)
	})
	s.subtreeSkipInstall()
	s.startCleanup()
	return s, nil
}

// subtreeSkipInstall makes the node's fills leave out the skipped subtrees.
func (s *Subscriber) subtreeSkipInstall() {
	if s.subtreeSkip == nil {
		return
	}
	s.cxoNode.Container().FillSkipSet(skycipher.PubKey(s.feedPK), func(schemaName string, val []byte) bool {
		if schemaName != treeEntrySchema {
			return false
		}
		var entry TreeEntry
		if _, err := encoder.DeserializeRawNoCopy(val, &entry); err != nil {
			return false // the split reports the damage
		}
		return s.subtreeSkip(entry.Name)
	})
}

// NewSubscriberTCP is NewSubscriber over the node's TCP, without dmsg. listenAddr may be ""
// to dial only, and the Subscriber owns the node.
func NewSubscriberTCP(listenAddr string, feedPK cipher.PubKey, conf SubConfig) (*Subscriber, error) {
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("cxo-treestore-sub")
	}

	cfg := node.NewConfig()
	cfg.Config = skyobject.NewConfig()
	cfg.Config.InMemoryDB = conf.InMemoryDB
	if conf.DataDir != "" {
		cfg.Config.DataDir = conf.DataDir
	}
	// Native-TCP: keep the TCP listener (NewNode starts it when non-empty;
	// "" = dial-only), disable UDP / RPC, and do NOT enable dmsg.
	cfg.TCP.Listen = listenAddr
	cfg.UDP.Listen = ""
	cfg.RPC = ""

	cxoNode, err := node.NewNode(cfg)
	if err != nil {
		return nil, err
	}

	s := &Subscriber{
		log:                conf.Logger,
		cxoNode:            cxoNode,
		ownsNode:           true,
		subtreeSkip:        conf.SubtreeSkip,
		feedPK:             feedPK,
		cache:              make(map[string][]byte),
		rootObservedSignal: make(chan struct{}),
	}

	cxoNode.SwapOnRootFilled(func(_ *node.Node, r *registry.Root) {
		s.handleRootFilled(r)
	})
	cxoNode.SwapOnFillingBreaks(func(_ *node.Node, r *registry.Root, err error) {
		s.handleFillingBreaks(r, err)
	})
	s.subtreeSkipInstall()
	s.startCleanup()
	return s, nil
}

// NewSubscriberOnNode attaches to a caller owned node, which Close does not release. A pair
// node needs this, since two nodes would collide on the pair port.
func NewSubscriberOnNode(cxoNode *node.Node, feedPK cipher.PubKey, conf SubConfig) (*Subscriber, error) {
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("cxo-treestore-sub")
	}
	s := &Subscriber{
		log:                conf.Logger,
		cxoNode:            cxoNode,
		ownsNode:           false,
		feedPK:             feedPK,
		cache:              make(map[string][]byte),
		rootObservedSignal: make(chan struct{}),
	}
	if conf.StoreBacked {
		s.storeBacked = true
		s.cache = nil
		s.storedBaseLoad()
	}
	cxoNode.CallbacksChange(func(cfg *node.Config) {
		filled, breaks := cfg.OnRootFilled, cfg.OnFillingBreaks
		cfg.OnRootFilled = func(n *node.Node, r *registry.Root) {
			if !s.closing.Load() {
				s.handleRootFilled(r)
			}
			if filled != nil {
				filled(n, r)
			}
		}
		cfg.OnFillingBreaks = func(n *node.Node, r *registry.Root, err error) {
			if !s.closing.Load() {
				s.handleFillingBreaks(r, err)
			}
			if breaks != nil {
				breaks(n, r, err)
			}
		}
	})
	return s, nil
}

// Connect dials the publisher over DMSG and subscribes. ctx bounds the dial, so it returns
// promptly on a half dead transport.
func (s *Subscriber) Connect(ctx context.Context, publisherPK cipher.PubKey) error {
	dmsgT := s.cxoNode.DMSG()
	if dmsgT == nil {
		return node.ErrAlreadyListen
	}

	conn, err := dmsgT.ConnectPK(ctx, publisherPK)
	if err != nil {
		return err
	}
	if err := conn.SubscribeContext(ctx, skycipher.PubKey(s.feedPK)); err != nil {
		return err
	}

	// Remember the publisher for the watchdog. Stored as a copy so
	// the watchdog goroutine doesn't alias a caller-owned variable.
	pk := publisherPK
	s.publisherPK.Store(&pk)
	// Reset the activity clock so a fresh subscribe does not look stale to the watchdog.
	s.lastUpdateNs.Store(time.Now().UnixNano())
	// Start the watchdog on the FIRST successful Connect only.
	s.reconnectStartOnce.Do(s.reconnectWatchdogStart)
	return nil
}

// ConnectTCP dials the publisher at host:port and subscribes, with ctx bounding both. The
// watchdog re-dials this address.
func (s *Subscriber) ConnectTCP(ctx context.Context, address string) error {
	tcpT := s.cxoNode.TCP()
	if tcpT == nil {
		return node.ErrAlreadyListen
	}
	conn, err := tcpT.ConnectContext(ctx, address)
	if err != nil {
		return err
	}
	if err := conn.SubscribeContext(ctx, skycipher.PubKey(s.feedPK)); err != nil {
		return err
	}

	// Remember the address for the watchdog (stored as a copy so the
	// watchdog goroutine doesn't alias a caller-owned variable).
	addr := address
	s.publisherAddr.Store(&addr)
	// Reset the activity clock — a fresh subscribe should not count as
	// stale; handleRootFilled bumps it on real updates.
	s.lastUpdateNs.Store(time.Now().UnixNano())
	// Start the watchdog on the FIRST successful connect only.
	s.reconnectStartOnce.Do(s.reconnectWatchdogStart)
	return nil
}

// reconnectWatchdogStart does nothing once Close has begun, which would not see it.
func (s *Subscriber) reconnectWatchdogStart() {
	s.reconnectMu.Lock()
	defer s.reconnectMu.Unlock()
	if s.closing.Load() {
		return
	}
	s.reconnectStop = make(chan struct{})
	s.reconnectKick = make(chan struct{}, 1)
	// The start orders the watchdog's reads of both, so it needs no lock.
	go s.runReconnectWatchdog()
}

// runReconnectWatchdog re-Connects quiet subscriptions, since a peer restart can kill the
// session unseen (#2713). It starts on first Connect and Close stops it.
func (s *Subscriber) runReconnectWatchdog() {
	s.runReconnectWatchdogWith(reconnectWatchdogTick, reconnectQuietThreshold)
}

// runReconnectWatchdogWith is the watchdog loop with a chosen tick, also used by tests.
func (s *Subscriber) runReconnectWatchdogWith(tickEvery, quietThreshold time.Duration) {
	tick := time.NewTicker(tickEvery)
	defer tick.Stop()
	kickRetries := 0
	var kickRetry <-chan time.Time
	for {
		kicked := false
		select {
		case <-s.reconnectStop:
			return
		case <-tick.C:
		case <-s.reconnectKick:
			// A fill broke, so re-Connect now to get the Root pushed again. Skip the quiet and last
			// gates, since lastUpdateNs may be zero.
			kicked, kickRetries, kickRetry = true, 0, nil
		case <-kickRetry:
			kicked, kickRetry = true, nil
		}
		// With no Root ever seen, skip the reconnect since the subscription may be settling. A kick
		// overrides this and leaves quiet 0, logged as fill break.
		last := s.lastUpdateNs.Load()
		var quiet time.Duration
		if !kicked {
			if last == 0 {
				continue
			}
			quiet = time.Since(time.Unix(0, last))
			if quiet < quietThresholdFor(quietThreshold, s.quietStreak.Load()) {
				continue
			}
		}
		// A stored TCP address takes precedence, otherwise re-Connect by publisher PK.
		addrPtr := s.publisherAddr.Load()
		pkPtr := s.publisherPK.Load()
		if addrPtr == nil && pkPtr == nil {
			continue
		}
		// Bounded so a hung dial cannot wedge the watchdog. It does not wait for a Root, as the next
		// tick catches a still quiet feed.
		s.reconnectAttempts.Add(1)
		if !kicked {
			s.quietStreak.Add(1)
		}
		ctx, cancel := context.WithTimeout(context.Background(), reconnectConnectTimeout)
		var (
			err    error
			target string
		)
		if addrPtr != nil {
			target = *addrPtr
			err = s.ConnectTCP(ctx, *addrPtr)
		} else {
			target = pkPtr.Hex()[:8]
			// An earlier kick re-used the cached conn and the fill still broke,
			// so that conn delivers Roots but not objects. Dial a fresh one.
			if streak := s.fillBreakStreak.Load(); kicked && streak >= 2 {
				if d := s.cxoNode.DMSG(); d != nil {
					d.Drop(*pkPtr)
					if s.log != nil {
						s.log.WithField("publisher", target).WithField("break_streak", streak).
							Info("treestore: reconnect-watchdog dropped the publisher conn after repeated fill breaks")
					}
				}
			}
			err = s.Connect(ctx, *pkPtr)
		}
		cancel()
		if err != nil {
			if s.log != nil {
				s.log.WithError(err).WithField("publisher", target).
					WithField("quiet_seconds", quiet.Seconds()).
					Debug("treestore: reconnect-watchdog re-Connect failed; will retry")
			}
			if kicked && kickRetries < reconnectKickRetries {
				kickRetry = time.After(reconnectKickRetryBase << kickRetries)
				kickRetries++
			}
			continue
		}
		kickRetry = nil
		if s.log != nil {
			s.log.WithField("publisher", target).
				WithField("quiet_seconds", quiet.Seconds()).
				Info("treestore: reconnect-watchdog re-Connected after quiet period")
		}
	}
}

// ConnectAndWaitForRoot is Connect that also waits for the first filled Root, since Connect
// only queues the subscribe frame. On ctx expiry the caller should retry.
func (s *Subscriber) ConnectAndWaitForRoot(ctx context.Context, publisherPK cipher.PubKey) error {
	// Reset the signal for this attempt, or an earlier closed one would report success without
	// a new handshake.
	s.rootObservedMu.Lock()
	s.rootObservedSignal = make(chan struct{})
	signal := s.rootObservedSignal
	s.rootObservedMu.Unlock()

	if err := s.Connect(ctx, publisherPK); err != nil {
		return err
	}
	select {
	case <-signal:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ConnectAndWaitForRootTCP is ConnectTCP that also waits for the first filled Root.
func (s *Subscriber) ConnectAndWaitForRootTCP(ctx context.Context, address string) error {
	s.rootObservedMu.Lock()
	s.rootObservedSignal = make(chan struct{})
	signal := s.rootObservedSignal
	s.rootObservedMu.Unlock()

	if err := s.ConnectTCP(ctx, address); err != nil {
		return err
	}
	select {
	case <-signal:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SetPrefixes limits what Get, Walk and OnUpdate show, empty meaning no filter. The whole
// feed still arrives (see SubConfig.SubtreeSkip).
func (s *Subscriber) SetPrefixes(prefixes []string) {
	cleaned := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		segs, err := SplitPath(p)
		if err != nil {
			continue
		}
		cleaned = append(cleaned, joinSegs(segs))
	}
	s.mu.Lock()
	s.prefixes = cleaned
	s.mu.Unlock()
}

// Get returns the cached value for path, or false if it is absent or outside the prefix
// filter.
func (s *Subscriber) Get(path string) ([]byte, bool) {
	if s.storeBacked {
		s.mu.RLock()
		match := s.matchesPrefixLocked(path)
		s.mu.RUnlock()
		if !match {
			return nil, false
		}
		return s.getStored(path)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.matchesPrefixLocked(path) {
		return nil, false
	}
	v, ok := s.cache[path]
	if !ok {
		return nil, false
	}
	out := make([]byte, len(v))
	copy(out, v)
	return out, true
}

// Walk calls fn for cached leaves under prefix that also match the prefix filter, in no
// particular order.
func (s *Subscriber) Walk(prefix string, fn func(path string, value []byte) bool) {
	if s.storeBacked {
		s.walkStoredPrefix(prefix, fn)
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for path, value := range s.cache {
		if !HasPrefix(path, prefix) {
			continue
		}
		if !s.matchesPrefixLocked(path) {
			continue
		}
		cp := make([]byte, len(value))
		copy(cp, value)
		if !fn(path, cp) {
			return
		}
	}
}

// WalkShared is Walk without copying. fn may keep the values but must not write to them.
func (s *Subscriber) WalkShared(prefix string, fn func(path string, value []byte) bool) {
	if s.storeBacked {
		s.walkStoredPrefix(prefix, fn)
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for path, value := range s.cache {
		if !HasPrefix(path, prefix) || !s.matchesPrefixLocked(path) {
			continue
		}
		if !fn(path, value) {
			return
		}
	}
}

// CacheSizeAndSampleKeys returns the cache size and up to maxSample keys, to tell an empty
// publisher Root from a filtered or lost snapshot.
func (s *Subscriber) CacheSizeAndSampleKeys(maxSample int) (int, []string) {
	if s.storeBacked {
		size := 0
		var out []string
		s.walkStoredPrefix("", func(path string, _ []byte) bool {
			if size < maxSample {
				out = append(out, path)
			}
			size++
			return true
		})
		return size, out
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	size := len(s.cache)
	if maxSample <= 0 {
		return size, nil
	}
	if maxSample > size {
		maxSample = size
	}
	out := make([]string, 0, maxSample)
	for k := range s.cache {
		if len(out) >= maxSample {
			break
		}
		out = append(out, k)
	}
	return size, out
}

// ErrIncompleteRoot is a Root CXO reported filled whose tree is missing
// objects locally. Later fills of that tree skip them, so only a new store helps.
var ErrIncompleteRoot = errors.New("treestore: filled Root is missing objects")

// FillState reports whether a whole Root was ever filled, and the last fill failure since.
// Partial salvage alone reports filled=false.
func (s *Subscriber) FillState() (filled bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.filled, s.fillErr
}

func (s *Subscriber) setFillErr(err error) {
	s.mu.Lock()
	s.fillErr = err
	fn := s.onFillErr
	s.mu.Unlock()
	if fn != nil {
		fn(err)
	}
}

// OnFillError registers a callback for each fill or walk failure. It runs
// on the CXO filler goroutine, so it must not block.
func (s *Subscriber) OnFillError(fn func(error)) {
	s.mu.Lock()
	s.onFillErr = fn
	s.mu.Unlock()
}

// OnUpdate sets the change callback, nil to clear. It runs under the subscriber's lock, so
// keep it short.
func (s *Subscriber) OnUpdate(cb UpdateCallback) {
	s.mu.Lock()
	s.callback = cb
	s.mu.Unlock()
}

// OnChange registers (or replaces) a callback that fires when a Root changed
// the cache, without building the UpdateEvent copies OnUpdate gets.
func (s *Subscriber) OnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Close stops the subscriber and releases the node only if it owns it. It is idempotent.
func (s *Subscriber) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	s.closing.Store(true)
	// Stop the watchdog before the node, so a reconnect does not see a half closed node.
	s.reconnectOnce.Do(func() {
		s.reconnectMu.Lock()
		stop := s.reconnectStop
		s.reconnectMu.Unlock()
		if stop != nil {
			close(stop)
		}
	})
	// Stop the sweeper before the node goes, since runCleanup touches the Container. It is nil
	// when the node is not owned.
	if s.cleanupStop != nil {
		close(s.cleanupStop)
		<-s.cleanupDone
	}
	if s.ownsNode {
		s.closeErr = s.cxoNode.Close()
	}
	return s.closeErr
}

// matchesPrefixLocked reports whether path matches any of the
// declared prefixes. Caller must hold s.mu (read or write).
func (s *Subscriber) matchesPrefixLocked(path string) bool {
	if len(s.prefixes) == 0 {
		return true
	}
	for _, p := range s.prefixes {
		if HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// handleRootFilled diffs the Root's tree against the cache and dispatches changes. It skips
// other feeds, since subscribers on a shared node all get every Root.
func (s *Subscriber) handleRootFilled(r *registry.Root) {
	if s.storeBacked {
		s.handleRootFilledStored(r)
		return
	}
	if r != nil && r.Pub != skycipher.PubKey(s.feedPK) {
		return // a feed of another subscriber on this node
	}
	if r == nil || len(r.Refs) == 0 {
		// An empty Root is still a live subscription, so signal it, or ConnectAndWaitForRoot would
		// block on an empty publisher.
		if r != nil && r.Pub == skycipher.PubKey(s.feedPK) {
			s.mu.Lock()
			s.filled, s.fillErr = true, nil
			s.mu.Unlock()
		}
		s.applySnapshot(nil)
		if r != nil && r.Pub == skycipher.PubKey(s.feedPK) {
			s.signalRootObserved()
		}
		return
	}
	if r.Pub != skycipher.PubKey(s.feedPK) {
		// A Root of another feed must be skipped, or it would corrupt this cache.
		return
	}

	c := s.cxoNode.Container()
	pack, err := c.Pack(r, Registry)
	if err != nil {
		s.log.WithError(err).Warn("treestore-sub: get pack failed")
		return
	}

	var rootNode TreeNode
	if err := r.Refs[0].Value(pack, &rootNode); err != nil {
		s.log.WithError(err).Warn("treestore-sub: decode root TreeNode failed")
		return
	}

	snap := make(map[string][]byte)
	if err := walkTree(pack, &rootNode, "", snap, s.subtreeSkip); err != nil {
		s.log.WithError(err).WithField("feed", s.feedPK.Hex()).WithField("seq", r.Seq).
			Warn("treestore-sub: walk tree failed")
		s.setFillErr(fmt.Errorf("%w: Root %d: %w", ErrIncompleteRoot, r.Seq, err))
		if isMissingObject(err) {
			s.feedDamagedRefill()
		}
		return
	}

	s.mu.Lock()
	s.filled, s.fillErr = true, nil
	s.mu.Unlock()
	s.applySnapshot(snap)
	// Only a walked Root of this feed counts as data flow for the watchdog (#2713).
	s.lastUpdateNs.Store(time.Now().UnixNano())
	// A successful fill clears the fill-break backoff so the next transient
	// break gets a fast kick again.
	s.fillBreakStreak.Store(0)
	s.quietStreak.Store(0)
	s.lastFillBreakKickNs.Store(0)
	// Wake any ConnectAndWaitForRoot caller, the subscription is now verified live.
	s.signalRootObserved()
	// The leaves are copied into s.cache, so ask the sweeper to drop the superseded Root.
	s.nudgeCleanup()
}

// subCleanupForceInterval is the unconditional sweep period, for quiet feeds and orphans
// that nudged sweeps miss. It matches cleanupForceInterval.
const subCleanupForceInterval = 10 * time.Minute

// startCleanup starts the CXDS sweep. Only constructors that own the node call it, since a
// shared node's owner sweeps it.
func (s *Subscriber) startCleanup() {
	s.cleanupNudge = make(chan struct{}, 1)
	s.cleanupStop = make(chan struct{})
	s.cleanupDone = make(chan struct{})
	go s.runCleanupLoop()
}

// nudgeCleanup asks for a sweep without ever blocking the CXO filler
// goroutine that calls it; a burst of Roots coalesces into one pass.
func (s *Subscriber) nudgeCleanup() {
	if s.cleanupNudge == nil {
		return
	}
	select {
	case s.cleanupNudge <- struct{}{}:
	default:
	}
}

// runCleanupLoop drops old Roots and frees rc zero objects, or memory grows without bound.
// keepLast=1 is enough, and it never touches a Root or items still being filled.
func (s *Subscriber) runCleanupLoop() {
	defer close(s.cleanupDone)

	t := time.NewTicker(subCleanupForceInterval)
	defer t.Stop()

	for {
		select {
		case <-s.cleanupStop:
			return
		case <-s.cleanupNudge:
			s.runCleanup()
		case <-t.C:
			s.runCleanup()
		}
	}
}

func (s *Subscriber) runCleanup() {
	c := s.cxoNode.Container()
	if err := cxoutils.RemoveRootObjects(c, 1); err != nil {
		s.log.WithError(err).Debug("treestore-sub: RemoveRootObjects failed; will retry on the next Root")
		return
	}
	if err := cxoutils.RemoveObjects(c); err != nil {
		s.log.WithError(err).Debug("treestore-sub: RemoveObjects failed; will retry on the next Root")
	}
}

// signalRootObserved closes the current rootObservedSignal if it is not closed yet.
func (s *Subscriber) signalRootObserved() {
	s.rootObservedMu.Lock()
	defer s.rootObservedMu.Unlock()
	select {
	case <-s.rootObservedSignal:
		// already closed; nothing to do
	default:
		close(s.rootObservedSignal)
	}
}

// handleFillingBreaks is the OnFillingBreaks callback, run when a Root fails to fill. Only
// the subscriber tracking that feed acts on it.
func (s *Subscriber) handleFillingBreaks(r *registry.Root, err error) {
	if r == nil {
		return
	}
	if r.Pub != skycipher.PubKey(s.feedPK) {
		return
	}
	// Recorded before the salvage below fires the update callback, so a
	// reader woken by it already sees that this fill did not complete.
	s.setFillErr(fmt.Errorf("fill Root %d: %w", r.Seq, err))
	// Merge the leaves a broken fill did fetch, or the cache stays empty on flaky links. A store
	// backed subscriber has no cache and waits for a whole fill.
	if !s.storeBacked {
		s.recoverPartialFill(r)
	}
	// Kick a re-Connect to retry the fill, backing off with fillBreakStreak, or a feed that
	// never fills floods the publisher and leaks its connections.
	streak := s.fillBreakStreak.Add(1)
	shift := min(streak-1, 6)                                        // 2s<<6 = 128s already exceeds the cap; avoid shift overflow
	backoff := min(fillBreakKickBase<<uint(shift), fillBreakKickMax) //nolint:gosec // shift is 0..6: streak starts at 1 and is capped above
	now := time.Now().UnixNano()
	if last := s.lastFillBreakKickNs.Load(); last != 0 && time.Duration(now-last) < backoff {
		s.log.WithError(err).
			WithField("feed", s.feedPK.Hex()).WithField("seq", r.Seq).
			WithField("break_streak", streak).
			Debug("treestore-sub: Root filling aborted; kick backed off (persistent break)")
		return
	}
	s.lastFillBreakKickNs.Store(now)
	s.log.WithError(err).
		WithField("feed", s.feedPK.Hex()).
		WithField("seq", r.Seq).
		WithField("break_streak", streak).
		Warn("treestore-sub: Root filling aborted; kicking a re-Connect to re-fetch")
	// Non-blocking — the cap-1 channel coalesces repeated breaks, and a nil
	// channel (watchdog never started, e.g. native-TCP pre-Connect) no-ops.
	s.reconnectMu.Lock()
	kick := s.reconnectKick
	s.reconnectMu.Unlock()
	select {
	case kick <- struct{}{}:
	default:
	}
}

// applySnapshot replaces the cache with snap and fires the callback for inserted, changed
// and deleted leaves.
func (s *Subscriber) applySnapshot(snap map[string][]byte) {
	s.mu.Lock()
	prev := s.cache
	s.cache = snap
	cb := s.callback
	onChange := s.onChange
	prefixes := s.prefixes
	s.mu.Unlock()

	if cb == nil && onChange == nil {
		return
	}

	var changes []UpdateEvent
	changed := false
	for path, newVal := range snap {
		if !pathMatchesAny(path, prefixes) {
			continue
		}
		if oldVal, had := prev[path]; !had || !bytesEqual(oldVal, newVal) {
			changed = true
			if cb == nil {
				break
			}
			changes = append(changes, UpdateEvent{Path: path, Value: append([]byte(nil), newVal...)})
		}
	}
	for path := range prev {
		if changed && cb == nil {
			break
		}
		if _, stillThere := snap[path]; stillThere {
			continue
		}
		if !pathMatchesAny(path, prefixes) {
			continue
		}
		changed = true
		changes = append(changes, UpdateEvent{Path: path, Value: nil})
	}
	if cb != nil && len(changes) > 0 {
		cb(changes)
	}
	if onChange != nil && changed {
		onChange()
	}
}

// recoverPartialFill merges the leaves present in a partly filled Root. It never deletes,
// since an absent leaf may just not have been fetched.
func (s *Subscriber) recoverPartialFill(r *registry.Root) {
	if r == nil || len(r.Refs) == 0 {
		return
	}
	pack, err := s.cxoNode.Container().Pack(r, Registry)
	if err != nil {
		return
	}
	var rootNode TreeNode
	if err := r.Refs[0].Value(pack, &rootNode); err != nil {
		return // the root TreeNode object itself wasn't fetched before the break
	}
	recovered := make(map[string][]byte)
	walkTreeBestEffort(pack, &rootNode, "", recovered)
	if len(recovered) == 0 {
		return
	}
	s.mergePartialSnapshot(recovered)
}

// mergePartialSnapshot inserts or updates recovered leaves, never deletes, and fires the
// callback for those that changed.
func (s *Subscriber) mergePartialSnapshot(recovered map[string][]byte) {
	s.mu.Lock()
	if s.cache == nil {
		s.cache = make(map[string][]byte)
	}
	var changes []UpdateEvent
	changed := false
	cb := s.callback
	onChange := s.onChange
	prefixes := s.prefixes
	for path, newVal := range recovered {
		if old, had := s.cache[path]; had && bytesEqual(old, newVal) {
			continue
		}
		s.cache[path] = newVal
		if pathMatchesAny(path, prefixes) {
			changed = true
			if cb != nil {
				changes = append(changes, UpdateEvent{Path: path, Value: append([]byte(nil), newVal...)})
			}
		}
	}
	s.mu.Unlock()

	if cb != nil && len(changes) > 0 {
		cb(changes)
	}
	if onChange != nil && changed {
		onChange()
	}
}

// walkTreeBestEffort is walkTree that skips unfetched objects instead of aborting.
func walkTreeBestEffort(pack registry.Pack, node *TreeNode, basePath string, out map[string][]byte) {
	n, err := node.Children.Len(pack)
	if err != nil {
		return
	}
	for i := range n {
		var entry TreeEntry
		if err := entryAt(pack, node, i, &entry); err != nil {
			if errors.Is(err, registry.ErrInvalidRefs) {
				break // the length is wrong, there is no further child
			}
			continue // this child's index object wasn't fetched; skip it
		}
		fullPath := entry.Name
		if basePath != "" {
			fullPath = basePath + "/" + entry.Name
		}
		if len(entry.Leaf) > 0 {
			out[fullPath] = leafValue(entry.Leaf)
			continue
		}
		if entry.Sub.Hash == (skycipher.SHA256{}) {
			continue
		}
		var sub TreeNode
		if err := entry.Sub.Value(pack, &sub); err != nil {
			continue // sub-node object not fetched before the break; skip
		}
		walkTreeBestEffort(pack, &sub, fullPath, out)
	}
}

// walkTree decodes the tree into out as full path to value. A non-nil skip names subtrees
// the fill left out.
func walkTree(pack registry.Pack, node *TreeNode, basePath string, out map[string][]byte, skip func(name string) bool) error {
	n, err := node.Children.Len(pack)
	if err != nil {
		return err
	}
	for i := range n {
		var entry TreeEntry
		if err := entryAt(pack, node, i, &entry); err != nil {
			return err
		}
		fullPath := entry.Name
		if basePath != "" {
			fullPath = basePath + "/" + entry.Name
		}
		if len(entry.Leaf) > 0 {
			out[fullPath] = leafValue(entry.Leaf)
			continue
		}
		// Sub-tree: decode and recurse.
		if entry.Sub.Hash == (skycipher.SHA256{}) || (skip != nil && skip(entry.Name)) {
			continue
		}
		var sub TreeNode
		if err := entry.Sub.Value(pack, &sub); err != nil {
			return err
		}
		if err := walkTree(pack, &sub, fullPath, out, skip); err != nil {
			return err
		}
	}
	return nil
}

// pathMatchesAny is a non-locking variant for use after the prefix
// list has been copied out from under s.mu.
func pathMatchesAny(path string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, p := range prefixes {
		if HasPrefix(path, p) {
			return true
		}
	}
	return false
}

func bytesEqual(a, b []byte) bool {
	return bytes.Equal(a, b)
}

// quietThresholdFor doubles base for each silent reconnect in streak, up to
// reconnectQuietMax.
func quietThresholdFor(base time.Duration, streak int64) time.Duration {
	d := base
	for i := int64(0); i < streak && d < reconnectQuietMax; i++ {
		d *= 2
	}
	if d > reconnectQuietMax {
		return reconnectQuietMax
	}
	return d
}

// entryAt decodes child i with its Leaf pointing into the stored object, so the cache is not
// a second copy of the feed.
func entryAt(pack registry.Pack, node *TreeNode, i int, entry *TreeEntry) error {
	hash, err := node.Children.HashByIndex(pack, i)
	if err != nil {
		return err
	}
	if hash == (skycipher.SHA256{}) {
		return registry.ErrRefsElementIsNil
	}
	val, err := pack.Get(hash)
	if err != nil {
		return err
	}
	*entry = TreeEntry{}
	_, err = encoder.DeserializeRawNoCopy(val, entry)
	return err
}

// leafValue returns a leaf without copying, with capacity cut to length so a reader's append
// cannot overwrite the stored object.
func leafValue(b []byte) []byte {
	return b[:len(b):len(b)]
}
