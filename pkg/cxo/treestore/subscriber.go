// Package treestore pkg/cxo/treestore/subscriber.go c2-net-cxo
// CXO subscriber.
//
// The subscriber maintains a private CXO Node, dials the publisher
// over DMSG, and subscribes to the publisher's feed PK. CXO's Filler
// resolves all referenced objects on each Root update; OnRootFilled
// then walks the tree, decodes leaves, and updates the local
// path→bytes cache. Callers register a callback to learn about
// changes; Get and Walk read the cache directly.
//
// Prefixes only limit what callers see. SubConfig.SubtreeSkip keeps
// subtrees from being fetched at all.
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

// reconnectQuietThreshold is how long the subscriber must see no
// Root activity before the watchdog assumes the connection is dead
// and re-Connects. Issue #2713: a peer's visor restart drops the
// existing dmsg session; the subscriber doesn't observe the close
// (the dmsg layer silently fails to surface it up to treestore) so
// the subscription stays "live" but nothing flows. 60s is well above
// any reasonable pair-batch publish cadence (today ~60s ticker on
// active feeds) but short enough that a peer-restart-stalled
// subscriber heals within ~90s end-to-end.
const reconnectQuietThreshold = 60 * time.Second

// reconnectWatchdogTick is the watchdog's poll interval. Half the
// quiet threshold so a stall is caught within at most threshold +
// tick. Cheap — one map read + one timestamp comparison per tick.
const reconnectWatchdogTick = 30 * time.Second

// reconnectQuietMax caps the backed-off quiet threshold (see quietStreak).
const reconnectQuietMax = 15 * time.Minute

// reconnectConnectTimeout bounds each watchdog-triggered Connect
// attempt. Matches the deadline pairing.Manager.PairAdd uses for
// the initial Connect; we don't want a hung dial to wedge the
// watchdog goroutine.
const reconnectConnectTimeout = 15 * time.Second

// A kicked re-Connect that fails is tried again after 1, 2 and 4 seconds,
// since the next tick acts only after the quiet threshold.
const (
	reconnectKickRetries   = 3
	reconnectKickRetryBase = time.Second
)

// fill-break kick backoff (see fillBreakStreak): the Nth consecutive
// fill-break kicks a reconnect only once fillBreakKickBase<<(N-1) has
// elapsed since the last kick, capped at fillBreakKickMax. So the first
// break kicks ~immediately, then 2s, 4s, 8s … up to the cap — a feed
// that never fills converges to the quiet-threshold watchdog cadence
// instead of tight-looping reconnects into the publisher's accept path.
const (
	fillBreakKickBase = 2 * time.Second
	fillBreakKickMax  = reconnectQuietThreshold
)

// UpdateEvent describes a single leaf change observed by the
// subscriber. Value is nil when the leaf was deleted (path missing
// in the new Root that was present in the previous one).
type UpdateEvent struct {
	Path  string
	Value []byte // nil = deleted
}

// UpdateCallback fires once per Root that finishes filling, after
// the local cache has been updated. Receives the slice of changes
// (insertions, modifications, deletions) since the previous Root.
// Implementations should be non-blocking; they're called from the
// CXO node's filler goroutine.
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

	// rootObservedMu guards rootObservedSignal so callers waiting on
	// a Root observation see a consistent channel even when a fresh
	// Connect resets the signal. Without the lock, a reconnect that
	// swaps the channel while handleRootFilled is mid-close would
	// race with a concurrent waiter reading the old reference.
	rootObservedMu sync.Mutex
	// rootObservedSignal closes once when a Root for this subscriber's
	// feedPK is filled. ConnectAndWaitForRoot resets it (creates a
	// fresh channel) before each Connect attempt so each connect/
	// reconnect cycle waits for its own Root observation, not stale
	// success from an earlier attempt.
	//
	// Pre-fix: Subscriber.Connect returned as soon as the underlying
	// Subscribe call queued the frame, with no guarantee a Root would
	// follow. Callers (peerSubs reconnect loop in skychat-group) saw
	// "success" + bumped their peer_last_inbound timestamp on a
	// half-attached state where the publisher never sent or the fill
	// walk never completed. ConnectAndWaitForRoot closes this
	// observation gap by waiting for the actual fill before
	// returning success — and resets per-attempt so an earlier Root
	// observation doesn't fast-path a fresh reconnect that hasn't
	// re-verified the channel.
	rootObservedSignal chan struct{}

	// lastUpdateNs is the unix-nano timestamp of the most recent
	// successful handleRootFilled call (i.e. the last time data
	// flowed end-to-end from publisher → subscriber). The reconnect
	// watchdog reads this; handleRootFilled bumps it. atomic.Int64
	// because reads happen on the watchdog goroutine while writes
	// happen on the CXO filler goroutine.
	lastUpdateNs atomic.Int64

	// publisherPK stores the most recent Connect target PK so the
	// watchdog has somewhere to re-Connect to. nil until first
	// Connect succeeds.
	publisherPK atomic.Pointer[cipher.PubKey]

	// publisherAddr stores the most recent ConnectTCP target address
	// (native-TCP mode) so the watchdog re-dials by address rather than
	// by discovery-resolved PK. When set it takes precedence over
	// publisherPK in the watchdog. nil until the first ConnectTCP
	// succeeds.
	publisherAddr atomic.Pointer[string]

	// reconnectMu guards reconnectStop / reconnectKick. Both are assigned
	// lazily on the first successful Connect and read by Close and by
	// handleFillingBreaks, which run on unrelated goroutines — the two
	// sync.Once values below order nothing between those parties (they are
	// DIFFERENT Onces, and Close's closeMu is not held by Connect). Held only
	// around the field access itself, never across a call, so it cannot
	// participate in a lock cycle.
	reconnectMu sync.Mutex
	// reconnectStop, when closed, terminates the watchdog. Created
	// when Connect is first called; closed by Close. Idempotent
	// close via reconnectOnce.
	reconnectStop chan struct{}
	reconnectOnce sync.Once
	// reconnectStartOnce guards starting the watchdog: we only spawn
	// the goroutine on the first successful Connect, not every
	// subsequent reconnect.
	reconnectStartOnce sync.Once
	// reconnectKick lets a fill-break (handleFillingBreaks) ask the
	// watchdog for an IMMEDIATE re-Connect instead of waiting out the
	// quiet threshold. Buffered (cap 1) so repeated breaks coalesce into
	// at most one pending kick. Created alongside reconnectStop.
	reconnectKick chan struct{}
	// fillBreakStreak counts consecutive fill-breaks since the last
	// successful fill; lastFillBreakKickNs is the last time a break kicked
	// a reconnect. Together they exponentially back the kick off so a feed
	// that PERSISTENTLY fails to fill (e.g. one too large to ever fetch
	// over a flaky link, like TPD's all-transports feed) can't tight-loop
	// reconnects and flood the publisher's accept path — a persistent break
	// converges to the plain quiet-threshold watchdog cadence, while a
	// transient break (fills after one reconnect) still recovers fast.
	// handleRootFilled resets the streak on success.
	fillBreakStreak     atomic.Int64
	lastFillBreakKickNs atomic.Int64
	// reconnectAttempts counts watchdog-triggered Connect attempts
	// (incremented BEFORE the Connect call regardless of outcome).
	// Surfaced only for tests; treat as opaque metric otherwise.
	reconnectAttempts atomic.Int64
	// quietStreak counts consecutive watchdog reconnects that were triggered by
	// silence alone and were not followed by a Root. Each one doubles the quiet
	// threshold up to reconnectQuietMax, so a feed that is simply idle (an empty
	// pairing feed, a registration feed with nothing new) is re-dialed every
	// ~15 min instead of every ~90 s by every subscriber on the network; a
	// stalled connection is still healed within the base threshold the first
	// time. Reset by handleRootFilled.
	quietStreak atomic.Int64

	// cleanupNudge / cleanupStop / cleanupDone drive the CXDS sweep
	// goroutine (runCleanupLoop). Non-nil only when this Subscriber owns
	// its node — a caller-owned node is swept by whoever owns it (a
	// co-hosted Publisher already runs the identical sweep). See
	// startCleanup.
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

	// DmsgPort overrides both the listen port (where this subscriber's
	// CXO node accepts inbound connections, typically unused for
	// subscribe-only flows) and the dial port (where Connect dials
	// the publisher). Zero falls back to cxotransport.DefaultCXOPort,
	// matching the system telemetry feed.
	//
	// Per-pair-feed callers set this to the pair's deterministic
	// publisher port so the subscriber dials the right place; multiple
	// subscribers on one visor must use distinct DmsgPort values to
	// avoid a Listen collision.
	DmsgPort uint16

	// Dial, when set, is how Connect reaches the publisher instead of a
	// plain dmsg dial (cxotransport.DMSGFactory.Dial).
	Dial func(ctx context.Context, addr dmsg.Addr) (net.Conn, error)

	// SubtreeSkip names subtrees that are never fetched, by their own path
	// segment. NewSubscriber and NewSubscriberTCP use it.
	SubtreeSkip func(name string) bool

	// StoreBacked keeps no copy of the feed in memory. Each Root is diffed
	// against the last applied one in the store, and Get and Walk read the
	// store. The node must keep at least two Roots of the feed.
	StoreBacked bool
}

// NewSubscriber creates a Subscriber that will receive updates from
// feedPK once Connect is called. The returned Subscriber owns its
// own CXO Node; Close releases it.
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
	// We're DMSG-only — disable the CXO node's default TCP/UDP/RPC
	// listeners (mirrors NewWithDMSG). Hardcoded ports otherwise
	// mean two Subscribers in the same process collide on bind, which
	// is the common case for per-pair-feed callers.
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

	// Use Swap helpers (synchronized) instead of direct Config()
	// mutation. The single-subscriber-per-node case still races with
	// the head goroutine's onRootFilled reader without sync — exposed
	// by treestore TestPeerSubMissesAfterReattach.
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

// NewSubscriberTCP is the native-TCP analog of NewSubscriber: it
// creates a Subscriber whose CXO node uses the built-in TCP transport
// (no dmsg, no discovery). Call ConnectTCP with the publisher's tcp
// address to attach. The returned Subscriber owns its node; Close
// releases it.
//
// listenAddr is the node's TCP listen address. Subscribe-only flows can
// pass "" (dial-only): the conn opened by ConnectTCP carries the
// publisher's Root pushes back, so a listener isn't required. Pass a
// real "host:port" when this node must also accept inbound (e.g. a pair
// node that publishes its own feed too).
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

// NewSubscriberOnNode attaches a Subscriber to an existing CXO node.
// Caller retains ownership of the node — the Subscriber's Close does
// NOT release it.
//
// Use case: per-pair feeds where one CXO node hosts both a publisher
// (owning its own feed) AND a subscriber (to the peer's feed). Two
// separate nodes don't work there because both would Listen on the
// same deterministic pair port and collide.
//
// The OnRootFilled callback is set on the node's config — the existing
// callback is preserved if the new subscription's feed PK doesn't
// match the incoming Root, so multiple subscribers can coexist on the
// same node by chaining handlers. Today only single-subscriber-per-node
// is exercised; chaining is a future extension.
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
	// SwapOnRootFilled / SwapOnFillingBreaks are atomic under
	// callbackMu, so a re-attach (Close then NewSubscriberOnNode)
	// doesn't race with the head goroutine's read at onRootFilled.
	// Pre-fix: TestPeerSubMissesAfterReattach surfaced the race
	// (treestore/peersub_reattach_test.go:337 re-attach call vs
	// node.go onRootFilled at the same instant).
	var prev func(*node.Node, *registry.Root)
	prev = cxoNode.SwapOnRootFilled(func(n *node.Node, r *registry.Root) {
		if !s.closing.Load() {
			s.handleRootFilled(r)
		}
		if prev != nil {
			prev(n, r)
		}
	})
	var prevFB func(*node.Node, *registry.Root, error)
	prevFB = cxoNode.SwapOnFillingBreaks(func(n *node.Node, r *registry.Root, err error) {
		if !s.closing.Load() {
			s.handleFillingBreaks(r, err)
		}
		if prevFB != nil {
			prevFB(n, r, err)
		}
	})
	return s, nil
}

// Connect dials the publisher over DMSG and subscribes to the feed
// PK provided at construction. Updates begin flowing on the next
// publish.
//
// ctx bounds the dial — when ctx is canceled or its deadline elapses
// before the underlying DMSG handshake completes, Connect returns
// ctx.Err() promptly instead of blocking on a half-dead transport.
// Cancellation is plumbed all the way to dmsg.Client.Dial via the
// (*DMSG).ConnectPK → (*DMSGFactory).Connect chain.
func (s *Subscriber) Connect(ctx context.Context, publisherPK cipher.PubKey) error {
	dmsgT := s.cxoNode.DMSG()
	if dmsgT == nil {
		return node.ErrAlreadyListen
	}

	conn, err := dmsgT.ConnectPK(ctx, publisherPK)
	if err != nil {
		return err
	}
	if err := conn.Subscribe(skycipher.PubKey(s.feedPK)); err != nil {
		return err
	}

	// Remember the publisher for the watchdog. Stored as a copy so
	// the watchdog goroutine doesn't alias a caller-owned variable.
	pk := publisherPK
	s.publisherPK.Store(&pk)
	// Reset the activity clock — a fresh subscribe should not count
	// as "stale" for the watchdog. handleRootFilled will bump it on
	// real updates.
	s.lastUpdateNs.Store(time.Now().UnixNano())
	// Start the watchdog on the FIRST successful Connect only.
	s.reconnectStartOnce.Do(func() {
		s.reconnectMu.Lock()
		s.reconnectStop = make(chan struct{})
		s.reconnectKick = make(chan struct{}, 1)
		s.reconnectMu.Unlock()
		// The watchdog's reads of both channels are ordered by this
		// goroutine start, so it needs no lock of its own.
		go s.runReconnectWatchdog()
	})
	return nil
}

// ConnectTCP is the native-TCP analog of Connect: it dials the
// publisher at the given tcp address over the node's TCP transport and
// subscribes to feedPK. Unlike Connect — which resolves a publisher PK
// through dmsg discovery — native TCP has no discovery, so the caller
// supplies the "host:port". The reconnect watchdog re-dials this same
// address (stored in publisherAddr) when the feed goes quiet.
//
// ctx is accepted for API symmetry with Connect and future cancellable
// dials; the current node TCP transport dials with its own timeout.
func (s *Subscriber) ConnectTCP(ctx context.Context, address string) error {
	_ = ctx
	tcpT := s.cxoNode.TCP()
	if tcpT == nil {
		return node.ErrAlreadyListen
	}
	conn, err := tcpT.Connect(address)
	if err != nil {
		return err
	}
	if err := conn.Subscribe(skycipher.PubKey(s.feedPK)); err != nil {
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
	s.reconnectStartOnce.Do(func() {
		s.reconnectMu.Lock()
		s.reconnectStop = make(chan struct{})
		s.reconnectKick = make(chan struct{}, 1)
		s.reconnectMu.Unlock()
		// The watchdog's reads of both channels are ordered by this
		// goroutine start, so it needs no lock of its own.
		go s.runReconnectWatchdog()
	})
	return nil
}

// runReconnectWatchdog polls for stalled subscriptions and re-Connects
// when the local subscriber has gone quiet for longer than the
// threshold. Fix for issue #2713: when a peer restarts, the dmsg
// session backing this subscription silently dies — the subscriber
// keeps thinking it's attached but no Root push arrives. The watchdog
// detects the silence and forces a fresh Connect to the peer's new
// publisher.
//
// Lifecycle: started on first successful Connect, stopped by Close.
// Safe to run on naturally-quiet feeds — Connect is idempotent
// (Subscribe-frame is harmless on a healthy connection), so a
// wasted reconnect on a feed that's just sleeping costs one dmsg
// dial + one Subscribe frame, no data loss.
func (s *Subscriber) runReconnectWatchdog() {
	s.runReconnectWatchdogWith(reconnectWatchdogTick, reconnectQuietThreshold)
}

// runReconnectWatchdogWith is the tickable inner loop used by both
// the production watchdog and tests that need to drive the loop with
// small intervals.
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
			// A fill broke (handleFillingBreaks): re-Connect NOW so the
			// publisher re-pushes the Root and the fill retries in seconds
			// rather than after the quiet threshold. Bypass the quiet/last
			// gates below — a fill-break means we saw a Root announcement
			// but couldn't fetch its objects (often "no connections to fill
			// from" when the source conn flapped, common for a browser wasm
			// subscriber over dmsg-WS), so lastUpdateNs may be zero.
			kicked, kickRetries, kickRetry = true, 0, nil
		case <-kickRetry:
			kicked, kickRetry = true, nil
		}
		// Snapshot last activity; if zero (no Root ever seen) we
		// skip the reconnect — the initial subscription may still
		// be settling. A kick overrides this (quiet stays 0, which the
		// log below reads as "reconnect was fill-break-triggered").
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
		// Native-TCP subscriptions re-dial by stored address; dmsg
		// subscriptions re-Connect by publisher PK. ConnectTCP takes
		// precedence when an address is set.
		addrPtr := s.publisherAddr.Load()
		pkPtr := s.publisherPK.Load()
		if addrPtr == nil && pkPtr == nil {
			continue
		}
		// Bounded re-Connect so a hung dial doesn't wedge the watchdog
		// past the next tick. ConnectAndWaitForRoot would be more
		// thorough (it confirms the new subscription actually delivers
		// a Root) but here we want a non-blocking refresh — the next
		// tick will catch a still-quiet feed.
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

// ConnectAndWaitForRoot is the atomic-subscribe variant of Connect:
// it dials, sends the subscribe frame, AND waits until the first Root
// for this subscriber's feedPK is filled (success) or ctx expires
// (failure). Returns nil only when a Root has actually been received
// and walked — the subscription is verifiably live at that point, not
// just "subscribe frame queued."
//
// Why this exists: plain Connect returns as soon as the underlying
// Subscribe call queues a frame. There's no guarantee the publisher
// ever responds, that the response reaches a healthy Conn, or that
// the fill walk completes. Callers that need a verified-live
// subscription (notably the per-peer reconnect loop in skychat-group's
// session.go, where a Connect-success bumps peer_last_inbound and is
// then assumed to mean "data is flowing") get half-attached zombies
// otherwise — the symptom seen across 2026-05-16/17 reliability runs
// where peerSub.Connect returned success but no events flowed for
// minutes after, until something kicked the state machine.
//
// Cancellation: if ctx expires before the first Root fills, the
// subscription frame may already be in-flight (we can't unsend it),
// but Connect-side bookkeeping won't have observed a successful
// re-attach. The caller should treat ctx-err returns as failure and
// retry via the standard reconnect backoff. If the late Root arrives
// after ctx-err return, it still fires handleRootFilled normally —
// it's only the synchronous-wait side that gave up.
func (s *Subscriber) ConnectAndWaitForRoot(ctx context.Context, publisherPK cipher.PubKey) error {
	// Reset the signal for THIS attempt before subscribing. Each
	// reconnect cycle expects a fresh Root push (post-#2647 the
	// publisher pushes a Root on every Subscribe); the previous
	// attempt's signal may have already closed, which would let
	// this attempt fast-path success without verifying the new
	// subscribe handshake actually completed.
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

// ConnectAndWaitForRootTCP is the native-TCP analog of
// ConnectAndWaitForRoot: it dials the publisher by address (ConnectTCP,
// no discovery) and waits until the first Root for this subscriber's
// feedPK fills, so the caller gets a verified-live subscription rather
// than just "subscribe frame queued". Used by the group session's
// per-peer dial loop in TCP mode.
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

// SetPrefixes restricts which paths surface via Get / Walk / the
// OnUpdate callback. An empty slice (or nil) means "no filter".
//
// The whole feed still arrives. SubConfig.SubtreeSkip limits that.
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

// Get returns the cached value for path. Returns (nil, false) if
// the path is not present in the cache, or if a prefix filter is
// active and path doesn't match any declared prefix.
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

// Walk invokes fn for every cached leaf at-or-under prefix. If a
// declared prefix filter is active, only paths that match BOTH the
// declared filter and the supplied walk prefix are visited.
// Visitation order is unspecified (cache map iteration); callers
// that need sorted output should accumulate and sort.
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

// WalkShared is Walk without the copy. The values are the cache's own,
// which are never modified in place, so fn may keep them but must not write
// to them.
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

// CacheSizeAndSampleKeys returns (totalCacheEntries, firstMaxSampleKeys).
// Operator-visibility helper: a non-zero cache total combined with a
// zero post-Walk snapshot means either the manager's prefix filter
// dropped everything (subscriber declared a too-narrow prefix), or
// the snapshot copy on the manager side has a bug. A zero cache
// total means the publisher's Root really was empty (or only filling
// reached this subscriber before the inspection ran).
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

// FillState reports whether a whole Root has been filled and walked since
// this subscriber was created, and the last fill failure since then. A
// cache built only from partial-fill salvage reports filled=false.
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

// OnUpdate registers (or replaces) the change callback. Pass nil to
// clear. The callback is invoked under the subscriber's lock — keep
// it short or copy state out before blocking.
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

// Close stops the subscriber. When the subscriber owns its CXO node
// (the NewSubscriber path), the node is also released; in
// NewSubscriberOnNode mode the caller retains ownership.
// Idempotent.
func (s *Subscriber) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	s.closing.Store(true)
	// Stop the reconnect watchdog before tearing down the node so a
	// concurrent reconnect attempt doesn't observe a half-closed
	// node mid-Connect. Idempotent — channel may already be nil if
	// Connect was never called.
	s.reconnectOnce.Do(func() {
		s.reconnectMu.Lock()
		stop := s.reconnectStop
		s.reconnectMu.Unlock()
		if stop != nil {
			close(stop)
		}
	})
	// Stop the sweeper before the node goes away — runCleanup touches the
	// Container, so it must not still be running when Close tears it down.
	// No final sweep: the node (and, for InMemoryDB, the whole CXDS) is
	// about to be dropped anyway, and a last O(CXDS) pass would only slow
	// Close down. Nil when this Subscriber does not own its node.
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

// handleRootFilled is the OnRootFilled callback. Walks the tree
// rooted at r, builds the new path→value snapshot, diffs against
// the previous cache, and dispatches changes.
//
// FeedPK gate: when multiple subscribers share a CXO node (each
// for a different feed PK — e.g. one peerSub per group member on
// the owner's node), every subscriber's handleRootFilled fires on
// every Root regardless of which feed produced it. Without this
// gate, a Root for feed A causes subscriber B (which targets a
// different feed) to walk A's tree and apply A's leaves to B's
// snapshot cache. The next Root for feed B then diffs against the
// polluted cache and emits spurious deletes for A's leaves plus
// "new" events for B's leaves. The on-the-wire messages are still
// correct (sender PK on the leaf JSON drives application routing),
// but per-peer cache invariants and per-peer-staleness signals
// are scrambled.
//
// Skip non-matching Roots cleanly. Same callback chain remains in
// place so the next subscriber in the chain still receives the
// Root (it'll do its own match check).
func (s *Subscriber) handleRootFilled(r *registry.Root) {
	if s.storeBacked {
		s.handleRootFilledStored(r)
		return
	}
	if r == nil || len(r.Refs) == 0 {
		// Root with no payload — could happen on startup before
		// the publisher has put anything. Treat as empty AND
		// signal first-root so ConnectAndWaitForRoot doesn't
		// block forever on a publisher whose tree is genuinely
		// empty (the subscription IS live; there's just nothing
		// to fill yet).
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
		// Root is for a different feed than this subscriber tracks.
		// The chained callback dispatcher fires every subscriber on
		// every Root; without this check each subscriber would walk
		// every feed's tree and corrupt its own cache.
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
	// Mark "data flowed" for the reconnect watchdog (#2713). Bumped
	// only on a feed-matching Root that walked successfully — non-
	// matching Roots or walk-failures don't count as live activity
	// for THIS subscriber's purposes.
	s.lastUpdateNs.Store(time.Now().UnixNano())
	// A successful fill clears the fill-break backoff so the next transient
	// break gets a fast kick again.
	s.fillBreakStreak.Store(0)
	s.quietStreak.Store(0)
	s.lastFillBreakKickNs.Store(0)
	// Signal any ConnectAndWaitForRoot caller blocked on this
	// subscriber that a Root was received and the fill walk
	// completed — the subscription is verifiably live now.
	s.signalRootObserved()
	// The walk above copied every leaf it cares about into s.cache, so
	// the Root we just superseded (and its whole object tree) is dead
	// weight in the CXDS from here on. Ask the sweeper to drop it.
	s.nudgeCleanup()
}

// subCleanupForceInterval is how often the subscriber's sweep runs even
// without a fill nudge — the backstop for a feed that went quiet while
// still holding superseded Roots, and for orphans a nudge-driven sweep
// missed (DelRoot's rc-decrement walk short-circuits on a missing hash,
// leaving siblings at rc>=1 until a later unconditional pass). Matches
// the publisher's cleanupForceInterval; the nudge remains the fast path.
const subCleanupForceInterval = 10 * time.Minute

// startCleanup arms the CXDS sweep goroutine. Called only from the
// constructors that give the Subscriber sole ownership of its node
// (NewSubscriber / NewSubscriberTCP); NewSubscriberOnNode shares a
// container whose owner — in practice a co-hosted Publisher, which has
// run this same sweep since #3047 — is responsible for cleaning it.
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

// runCleanupLoop drops superseded Roots and frees CXDS entries whose
// reference count fell to zero.
//
// CXO reclaims nothing on its own: a filled Root and every object under
// it stay at rc>=1 forever unless something calls DelRoot and then
// sweeps the rc==0 remainder. The Publisher has done that since #3047;
// the Subscriber never did, so it accumulated every version of every
// leaf it had ever filled. With InMemoryDB — what cxosub.Manager gives
// every visor's feed subscribers — that is unbounded heap growth, and
// because memoryCXDS.Set keeps the caller's slice by reference the
// retained bytes are the msg.Decode buffers the fill decoded them from
// (which is why heap profiles pinned the growth on
// encoder.DeserializeRawToValue under Conn.receiveMsg rather than on
// anything that looks like storage).
//
// keepLast=1: the subscriber re-walks the whole tree on every Root and
// keeps what it needs in s.cache, so only the newest Root has any value
// to it. RemoveRootObjects works off the last FULL Root's seq, so a
// newer Root still being filled is never touched, and RemoveObjects
// skips keys the Cache is tracking (an in-flight fill's wanted items).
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

// signalRootObserved closes the current rootObservedSignal channel
// if not already closed. Idempotent per-channel: a reconnect that
// reset the signal via ConnectAndWaitForRoot would have already
// swapped to a fresh channel by the time the previous Root's late
// fill triggered handleRootFilled, so closing the old channel here
// is harmless. Used by handleRootFilled's match-feed branches.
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

// handleFillingBreaks is the OnFillingBreaks callback. Fires when a
// Root the subscriber received fails to fill — typically because a
// transient dmsg blip during the post-Subscribe fetch interrupted the
// recursive walk that resolves child objects. Before this hook was
// wired, the failure was completely silent: the subscriber's filler
// dropped the Root, no UpdateEvents fired, and the subscriber stayed
// empty (or out-of-date) until the publisher pushed a new Root.
//
// FeedPK gate matches handleRootFilled — when multiple subscribers
// share a CXO node, only the one tracking this Root's feed should
// take the failure as its own.
//
// Today's behavior is log-only. Pairing this with #2647 (publisher
// always pushes Root on duplicate Subscribe) covers the common
// recovery path: subscriber's next reconnect-driven Subscribe gets
// the Root pushed again. A more proactive recovery (subscriber
// requests an immediate re-push from its CXO node here) is a future
// follow-up.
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
	// Best-effort partial-object salvage. CXO fills top-down and keeps
	// whatever objects it fetched before the break (the filler doesn't roll
	// the store back), so a truncated fill of a big/deep tree usually still
	// has SOME leaves present. handleRootFilled never fires for a broken
	// fill, so without this the subscriber cache stays empty (or stale) until
	// a later fill completes end-to-end — the failure mode that leaves TPD's
	// big serve-side feeds (all-transports, per-visor uptimes) permanently
	// cache-missing over a flaky link. Walk the partially-filled tree,
	// tolerating unfetched objects, and MERGE whatever leaves landed into the
	// cache. This is the subscriber-side analog of the aggregator's
	// recoverTransportListOnBreak (pkg/deployment/tpd/cxoaggregator).
	// A store-backed subscriber has no cache to merge into; the next whole
	// fill reports everything since the last applied Root.
	if !s.storeBacked {
		s.recoverPartialFill(r)
	}
	// Proactive recovery (the follow-up this hook's comment anticipated):
	// ask the watchdog to re-Connect so the publisher re-pushes the Root and
	// the fill retries, instead of waiting out the quiet threshold (~90s).
	// BUT exponentially back off (fillBreakStreak) so a feed that never fills
	// — e.g. one too large to fetch over a flaky link, like TPD's
	// all-transports feed — can't tight-loop reconnects and flood the
	// publisher's accept path (that regressed TPD into a multi-GB accept-side
	// connection leak). A transient break fills after one reconnect and the
	// streak resets in handleRootFilled; a persistent break converges to the
	// quiet-threshold watchdog cadence.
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

// applySnapshot replaces the cache with snap and fires the change
// callback for inserted / modified / deleted leaves relative to the
// previous cache contents.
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

// recoverPartialFill is the OnFillingBreaks salvage path. It walks the
// (partially filled) Root tree tolerantly — skipping any object the fill
// never fetched instead of aborting on the first miss — and merges whatever
// leaves ARE present into the cache. Used only to add/refresh leaves: it
// never deletes (a leaf absent here may simply not have been fetched, not
// removed by the publisher), so a partial fill can only improve the cache.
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

// mergePartialSnapshot merges recovered leaves into the cache (insert or
// update only, never delete) and fires the change callback for the leaves
// that actually changed. Unlike applySnapshot it keeps existing entries that
// aren't in recovered, so a partial salvage never discards good data.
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

// walkTreeBestEffort is the fault-tolerant variant of walkTree used for
// partial-fill salvage: a child whose index/sub/leaf object was never
// fetched (its Value call errors) is simply skipped rather than aborting the
// whole walk, so every leaf that DID land is still collected.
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

// walkTree recursively decodes TreeNode → TreeEntries → leaves,
// populating out with full-path → value bytes. A non-nil skip names the
// subtrees the fill left out.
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

// quietThresholdFor is the silence the watchdog tolerates after streak
// consecutive silence-only reconnects: base, 2×base, 4×base … capped at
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

// entryAt decodes child i of node with its Leaf pointing into the stored
// object rather than into a fresh copy of it. The registry decoder copies any
// object with a byte slice before decoding, which made the cache a second
// copy of the feed beside the CXO store and reallocated every leaf on every
// Root.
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

// leafValue returns a decoded leaf for the cache without copying it, so the
// cache, the CXO store and every snapshot built from the cache share one
// copy. The capacity is cut to the length so an append by a reader
// reallocates instead of writing over the rest of the stored object.
func leafValue(b []byte) []byte {
	return b[:len(b):len(b)]
}
