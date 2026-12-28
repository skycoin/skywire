// Package group pkg/skychat/group/session.go c3-app-chat
//
// Lifecycle of one live group session, one per (group, role). Each member publishes its own
// feed and follows others. ModePrivate bodies are AES-256-GCM sealed.
package group

import (
	"cmp"
	"container/heap"
	"context"
	cryptoRand "crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skychat/message"
)

// cryptoRandRead aliases crypto/rand.Read for newRelayMsgID.
var cryptoRandRead = cryptoRand.Read

// errSessionClosed reports a peer-sub reconcile after teardown nil'd s.peerSubs.
// Callers log it at Debug, as there is nothing left to reconcile.
var errSessionClosed = errors.New("group: session closed")

// MessagePathPrefix is the path prefix of message leaves in a group feed, as in pairing.
const MessagePathPrefix = "msgs"

// messagePath is msgs/<sender>/<YYYYMM>/<DD>/<ts>/<seq> in UTC, so a fill fetches one day.
// Older visors wrote msgs/<sender>/<ts>/<seq>, and readers take both.
func messagePath(sender cipher.PubKey, ts time.Time, seq uint64) string {
	ts = ts.UTC()
	return MessagePathPrefix + "/" + sender.Hex() + "/" + ts.Format("200601") + "/" + ts.Format("02") + "/" +
		strconv.FormatInt(ts.UnixNano(), 10) + "/" + strconv.FormatUint(seq, 10)
}

// heartbeatPath is the one leaf heartbeats overwrite. It is under msgs/ because older
// members subscribe there and count it as liveness.
func heartbeatPath(sender cipher.PubKey) string {
	return MessagePathPrefix + "/" + sender.Hex() + "/heartbeat"
}

// MirrorPathPrefix is the old admin re-publish prefix, kept so legacy data parses.
// Deprecated: unused by current code, remove after the legacy-publisher TTL elapses.
const MirrorPathPrefix = "mirror"

// RosterPathPrefix is the prefix of signed roster mutations, at "<prefix>/<seq>" on the
// issuing admin's feed. See docs/skychat_group_gossip_rfc.md.
const RosterPathPrefix = "roster"

// AdminPathPrefix is the prefix of signed promote and demote mutations, with the same seq
// scheme as RosterPathPrefix.
const AdminPathPrefix = "admin"

// dedupKey returns the "<senderPK>/<ts>/<seq>" tail of a message path for inbox dedup.
// It returns "" for non-message paths, which must not join the dedup window.
func dedupKey(path string) string {
	prefix := MessagePathPrefix + "/"
	if strings.HasPrefix(path, prefix) {
		return path[len(prefix):]
	}
	return ""
}

// inboxDedupCap bounds the per-session set that suppresses duplicate deliveries of one
// message arriving by several paths.
const inboxDedupCap = 1024

// recentSet is a fixed-capacity FIFO set, not LRU, so duplicates do not keep keys alive.
// It is mutex-guarded since peerSubs call Add concurrently.
type recentSet struct {
	mu    sync.Mutex
	cap   int
	order []string
	idx   map[string]struct{}
}

func newRecentSet(capacity int) *recentSet {
	if capacity <= 0 {
		capacity = inboxDedupCap
	}
	return &recentSet{cap: capacity, idx: make(map[string]struct{}, capacity)}
}

// Has reports whether key was added and is still in the window.
func (r *recentSet) Has(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.idx[key]
	return ok
}

// Add inserts key and reports whether it was new in the window. An empty key is always new,
// so callers should skip Add for paths that must not dedup.
func (r *recentSet) Add(key string) bool {
	if key == "" {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.idx[key]; ok {
		return false
	}
	r.idx[key] = struct{}{}
	r.order = append(r.order, key)
	if len(r.order) > r.cap {
		evict := r.order[0]
		r.order = r.order[1:]
		delete(r.idx, evict)
	}
	return true
}

// MessageHandler is called for each new message, after decryption, from the subscriber
// goroutine, so it must not block. senderPK is Message.SenderPK, not from the leaf path.
type MessageHandler func(groupID string, senderPK cipher.PubKey, msg Message)

// Config is the input to Session.Open, like pairing.Config with Record and Role in place of
// the PeerPK fields.
type Config struct {
	// MyPK / MySK identify this visor.
	MyPK cipher.PubKey
	MySK cipher.SecKey

	// Record is the persisted group state, already loaded from group.Store by the caller.
	Record Record

	// DmsgC is the shared DMSG client.
	DmsgC *dmsg.Client

	// DataDir is the per-visor parent of CXO state, with a group/<id>/ subtree per Session.
	// It is ignored when InMemoryDB is set.
	DataDir string

	// InMemoryDB keeps the CXO tree in memory, as the js/wasm visor has no disk. State resets on
	// tab reload and re-subscribing replays it.
	InMemoryDB bool

	// Logger is optional; nil falls back to a tag-based default.
	Logger *logging.Logger

	// BatchWindow forwards to the publisher (see treestore.PubConfig).
	BatchWindow time.Duration

	// HeartbeatInterval, if > 0, publishes a heartbeat so quiet groups keep SubscriberAlive
	// true. Zero disables it. 30s is recommended.
	HeartbeatInterval time.Duration

	// TCPListenAddr selects native TCP when DmsgC is nil, as in standalone skychat --cxo mode.
	TCPListenAddr string

	// PeerAddrs maps a peer PK to "host:port" for the TCP path, which has no discovery.
	// It is ignored under dmsg.
	PeerAddrs map[cipher.PubKey]string

	// PeerFanout is how many non-admins a non-admin follows. 0 means the default and negative
	// disables it here. Record.PeerBackfillDisabled turns it off for the whole group.
	PeerFanout int

	// MemoryMessages is how many of its own messages stay in memory when the store is on disk.
	// 0 means DefaultMemoryMessages, and negative keeps the whole feed.
	MemoryMessages int
}

// peerFanout returns the fanout with the default applied. Keep the POINTER receiver, as a
// value receiver copies Record and races the reconcilers under Session.membersMu.
func (cfg *Config) peerFanout() int {
	if cfg.PeerFanout == 0 {
		return defaultPeerFanout
	}
	if cfg.PeerFanout < 0 {
		return 0
	}
	return cfg.PeerFanout
}

// Session is one live group as owner or member. It is safe for concurrent use after Open,
// and Send and Close may be called from any goroutine.
type Session struct {
	cfg  Config
	port uint16

	// pub is set on every role. Each session publishes its own messages here, and members
	// allowlist Record.Members so that peers can subscribe.
	pub *treestore.Publisher
	// sub is the legacy subscriber to the OWNER's feed, kept for old owners.
	// Member role only, nil on owner sessions.
	sub *treestore.Subscriber

	// peerSubs has one CXO subscriber per other followed member. Connect dials them and
	// SetAllowlist changes them. Guarded by peerSubsMu.
	peerSubsMu sync.RWMutex
	peerSubs   map[cipher.PubKey]*treestore.Subscriber

	// relayDmsg and relaySkynet listen on Record.Port+1. skynet is bound later, once the
	// SkywireNetworker registers, and either may be nil.
	relayDmsg   net.Listener
	relaySkynet net.Listener
	relayMu     sync.Mutex // guards relaySkynet assignment from the binder goroutine
	relayCtx    context.Context
	relayCancel context.CancelFunc
	relayWG     sync.WaitGroup

	// seq disambiguates messages with the same nanosecond timestamp.
	seq atomic.Uint64

	// membersMu guards the live member list that isMember reads. It is separate from the
	// publisher's subscriber allowlist, so both need updating.
	membersMu sync.RWMutex
	members   []cipher.PubKey

	handler MessageHandler
	// onRosterChange gets the reconciled members and admins so the manager can persist them.
	// See SetRosterChangeHandler.
	onRosterChange func(members, admins []cipher.PubKey)
	// onRemoved is invoked when an admin removes this visor from the group.
	// See SetRemovedHandler.
	onRemoved func()
	// onModChange gets the converged moderation state so the manager can persist it.
	// See SetModChangeHandler.
	onModChange func(ModState)
	// onMessageRemoved runs after a message remove record is applied. See
	// SetMessageRemovedHandler.
	onMessageRemoved func(RemovedMessage)
	// onInfoChange runs after a rename record is applied. See
	// SetInfoChangeHandler.
	onInfoChange func(name string, at time.Time)
	// onKeyChange gets the key state after a rotation. Losing one across a restart leaves this
	// visor unable to read, see SetKeyChangeHandler.
	onKeyChange func(KeyState)
	// onJoinRequest decides join requests and is set by the Manager. nil, as on the native TCP
	// path, refuses every request.
	onJoinRequest JoinRequestHandler
	// onLeave removes a member that asked to leave. See SetLeaveHandler.
	onLeave LeaveHandler
	log     *logging.Logger

	// lastInboundNs is the single liveness signal in unix ns, bumped by any inbound event and
	// seeded from Record.LastMessageAt at Open. Atomic for the lock-free /status path.
	lastInboundNs atomic.Int64

	// closed makes SubscriberAlive false after Close. Owner sessions ignore it.
	closed atomic.Bool
	// closeOnce / closeErr make Close concurrency-safe and idempotent.
	closeOnce sync.Once
	closeErr  error

	// heartbeatCancel stops the owner-side heartbeat emission loop.
	// nil for member-role sessions or when HeartbeatInterval=0.
	heartbeatCancel context.CancelFunc
	heartbeatWG     sync.WaitGroup

	// dedup holds recently seen (sender, ts, seq) keys across all peerSubs, bounded by
	// inboxDedupCap. Set at Open and never replaced.
	dedup *recentSet

	// peerLastInboundNs is liveness per peerSub, so a chatty peer cannot hide a dead one.
	// Entries follow peerSubs, and peerSubsMu guards the map.
	peerLastInboundNs map[cipher.PubKey]*atomic.Int64

	// peerUpdateCount counts OnUpdate calls with events per peerSub, to locate dropped
	// messages. It lives and is guarded like peerLastInboundNs.
	peerUpdateCount map[cipher.PubKey]*atomic.Uint64

	// subLastInboundNs is the liveness signal of the legacy s.sub, which is outside peerSubs.
	// Without it a wedged s.sub is never reconnected. Member role only.
	subLastInboundNs atomic.Int64

	// rosterSeq and adminSeq number gossip leaves on this publisher's feed, starting at 1.
	// They continue from the stored feed after a restart, see gossipSeq.
	rosterSeq gossipSeq
	adminSeq  gossipSeq
	// modSeq is the same counter for ModerationPathPrefix/<seq>.
	modSeq gossipSeq
	// keySeq is the same counter for KeyPathPrefix/<seq>.
	keySeq gossipSeq

	// msgsSealed counts messages sealed under the current key, for key rotation. It is not
	// persisted, so a restart only delays rotation, and the age rule still holds.
	msgsSealed atomic.Uint64

	// Live moderation state, guarded by membersMu like members to avoid a lock ordering hazard.
	banned   []cipher.PubKey
	muted    []cipher.PubKey
	readOnly bool
	// mutedSince and readOnlySince make those gates forward-only, see Record.MutedSince.
	// They are keyed by hex PK.
	mutedSince    map[string]time.Time
	readOnlySince time.Time

	// mutationSeen is the replay guard's watermarks, guarded by membersMu and persisted by
	// onMutationSeen.
	mutationSeen   map[string]time.Time
	onMutationSeen func(map[string]time.Time)

	// deferredGossip holds sealed leaves that arrived before their key. It has its own mutex
	// because replaying takes membersMu, which would deadlock. See gossip_seal.go.
	deferredGossipMu sync.Mutex
	deferredGossip   []deferredGossipLeaf

	unread unreadLeaves
}

// subscriberStaleThreshold is defined in manager.go.

// HeartbeatMarker is the body of owner heartbeats. They count as liveness but never reach
// the handler or inbox.
const HeartbeatMarker = "__skychat_group_heartbeat__"

// Heartbeat reports whether msg is a heartbeat probe, so the inbox layer can filter it.
func Heartbeat(msg Message) bool { return msg.Text == HeartbeatMarker }

// relayPortOffset is the delta from the CXO publish port to the relay listener.
const relayPortOffset uint16 = 1

// RelayMessage is a member's submission to the owner's relay, unencrypted apart from the
// transport. A MsgID asks for a RelayAck, and either side may lack ack support.
type RelayMessage struct {
	SenderPK cipher.PubKey `json:"sender_pk"`
	Text     string        `json:"text"`
	TS       time.Time     `json:"ts"`
	MsgID    string        `json:"msg_id,omitempty"`
}

// RelayAck is the owner's reply, on the same framing, once publishAs has committed the leaf.
// Ack=true tells it apart from future relay envelopes.
type RelayAck struct {
	Ack   bool   `json:"ack"`
	MsgID string `json:"msg_id,omitempty"`
}

// relayAckReadTimeout caps the member's wait for a RelayAck, long enough for a slow commit.
const relayAckReadTimeout = 5 * time.Second

// feedFillParallel is how many objects of a member's feed are fetched at once. A feed
// holds thousands of small ones, and each takes a round trip.
const feedFillParallel = 32

// newPublisher builds the session's CXO publisher over dmsg if cfg.DmsgC is set, else over
// native TCP on cfg.TCPListenAddr.
func (cfg *Config) newPublisher(pc treestore.PubConfig) (*treestore.Publisher, error) {
	if cfg.storeOnDisk() {
		pc.MemoryEntries = cfg.memoryEntries()
	}
	if cfg.InMemoryDB {
		// The browser visor has no filesystem, so keep the CXO tree in memory, also over dmsg.
		pc.InMemoryDB = true
	}
	// Chat is interactive: publish a lone message at once, coalesce bursts.
	pc.LeadingEdge = true
	pc.FillParallel = feedFillParallel
	if cfg.DmsgC != nil {
		return treestore.NewWithDMSG(dmsgcxo.Network{Client: cfg.DmsgC}, cfg.MySK, pc)
	}
	// Use the in-memory CXDS on native TCP. The disk store failed to set up the feed head, and
	// subscribers got "no such head".
	pc.InMemoryDB = true
	return treestore.NewWithTCP(cfg.TCPListenAddr, cfg.MySK, pc)
}

// DefaultMemoryMessages is how many messages of a group feed stay in memory
// by default when its CXO store is on disk.
const DefaultMemoryMessages = 1000

// storeOnDisk reports whether the session's CXO store is a file, so settled
// history can leave memory.
func (cfg *Config) storeOnDisk() bool {
	return cfg.DmsgC != nil && !cfg.InMemoryDB
}

// memoryEntries is the treestore budget for MemoryMessages: a message is a
// timestamp node holding one seq leaf, two entries.
func (cfg *Config) memoryEntries() int {
	switch {
	case cfg.MemoryMessages < 0:
		return 0
	case cfg.MemoryMessages == 0:
		return 2 * DefaultMemoryMessages
	}
	return 2 * cfg.MemoryMessages
}

// subConfig is the config of every subscriber. On disk it keeps no copy of the peer's feed
// and diffs each Root against the last stored one.
func (cfg *Config) subConfig(log *logging.Logger) treestore.SubConfig {
	return treestore.SubConfig{Logger: log, StoreBacked: cfg.storeOnDisk()}
}

func Open(cfg Config) (*Session, error) {
	if cfg.DmsgC == nil && cfg.TCPListenAddr == "" {
		return nil, errors.New("group: Open: DmsgC or TCPListenAddr (native-TCP mode) required")
	}
	if cfg.Record.ID == "" {
		return nil, errors.New("group: Open: Record.ID required")
	}
	if cfg.Record.OwnerPK == (cipher.PubKey{}) {
		return nil, errors.New("group: Open: Record.OwnerPK required")
	}
	if cfg.Record.Port == 0 {
		return nil, errors.New("group: Open: Record.Port required")
	}
	if !cfg.Record.Mode.IsValid() {
		return nil, fmt.Errorf("group: Open: invalid Mode %q", cfg.Record.Mode)
	}
	if cfg.Record.Mode == ModePrivate && len(cfg.Record.AESKey) != 32 {
		return nil, fmt.Errorf("group: Open: private mode requires 32-byte AESKey, got %d", len(cfg.Record.AESKey))
	}
	if cfg.DataDir == "" && !cfg.InMemoryDB {
		return nil, errors.New("group: Open: DataDir required (unless InMemoryDB)")
	}

	log := cfg.Logger
	if log == nil {
		log = logging.MustGetLogger("skychat-group")
	}

	switch cfg.Record.Role {
	case RoleOwner:
		return openOwner(cfg, log)
	case RoleMember:
		return openMember(cfg, log)
	default:
		return nil, fmt.Errorf("group: Open: invalid Role %q", cfg.Record.Role)
	}
}

// feedKeepRoots keeps about five minutes of heartbeat Roots, so a member on a
// slow link can finish filling a Root after the next one is published.
const feedKeepRoots = 10

// openOwner brings up a publisher with the member allowlist plus
// the relay listener that members dial when submitting messages.
func openOwner(cfg Config, log *logging.Logger) (*Session, error) {
	pub, err := cfg.newPublisher(treestore.PubConfig{
		BatchWindow:         cfg.BatchWindow,
		Logger:              log,
		DataDir:             filepath.Join(cfg.DataDir, "group", cfg.Record.ID),
		DmsgPort:            cfg.Record.Port,
		SubscriberAllowlist: append([]cipher.PubKey(nil), cfg.Record.Members...),
		// Content is re-synced on reconnect, so losing a torn batch in a crash is acceptable.
		NoSyncCXDS: true,
		KeepRoots:  feedKeepRoots,
	})
	if err != nil {
		return nil, fmt.Errorf("group: Open owner: build publisher: %w", err)
	}

	// Relay listeners on the +1 port over dmsg and skynet. A failure is not fatal, and only
	// both failing disables member-side send.
	relayPort := cfg.Record.Port + relayPortOffset
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		cfg: cfg, port: cfg.Record.Port, pub: pub, log: log,
		members:       append([]cipher.PubKey(nil), cfg.Record.Members...),
		banned:        append([]cipher.PubKey(nil), cfg.Record.Banned...),
		muted:         append([]cipher.PubKey(nil), cfg.Record.Muted...),
		mutedSince:    copyMuteTimes(cfg.Record.MutedSince),
		readOnly:      cfg.Record.ReadOnly,
		readOnlySince: cfg.Record.ReadOnlySince,
		mutationSeen:  copyWatermarks(cfg.Record.MutationSeen),
		relayCtx:      ctx, relayCancel: cancel,
		peerSubs:          make(map[cipher.PubKey]*treestore.Subscriber),
		peerLastInboundNs: make(map[cipher.PubKey]*atomic.Int64),
		peerUpdateCount:   make(map[cipher.PubKey]*atomic.Uint64),
		dedup:             newRecentSet(inboxDedupCap),
	}
	s.gossipSeqResume()
	pub.OnRecovered(s.onRecovered)

	// The owner follows every member's feed directly. Subs are created here and Connect dials
	// them. Owners are always admins, so no non-admin filtering applies.
	for _, peerPK := range cfg.Record.Members {
		if peerPK == cfg.MyPK {
			continue
		}
		ps, err := treestore.NewSubscriberOnNode(pub.Node(), peerPK, cfg.subConfig(log))
		if err != nil {
			log.WithError(err).WithField("peer", peerPK.String()).
				Warn("group: owner peer-sub create failed; group still usable via legacy relay path")
			continue
		}
		ps.SetPrefixes(subscribedPrefixes())
		s.peerLastInboundNs[peerPK] = new(atomic.Int64)
		s.peerUpdateCount[peerPK] = new(atomic.Uint64)
		ps.OnUpdate(s.makePeerOnUpdate(peerPK))
		s.peerSubs[peerPK] = ps
	}
	s.startRelayListeners(relayPort)

	// Heartbeats let members detect a silently stalled subscriber. Zero interval disables them.
	if cfg.HeartbeatInterval > 0 {
		hbCtx, hbCancel := context.WithCancel(context.Background())
		s.heartbeatCancel = hbCancel
		s.heartbeatWG.Add(1)
		go s.runHeartbeatLoop(hbCtx, cfg.HeartbeatInterval)
	}
	return s, nil
}

// startRelayListeners needs relayCtx set. Every role serves join requests, only owners take
// chat submissions, and native TCP mode binds nothing.
func (s *Session) startRelayListeners(relayPort uint16) {
	if s.cfg.DmsgC == nil {
		return
	}
	if dmsgLis, err := s.cfg.DmsgC.Listen(relayPort); err != nil {
		s.log.WithError(err).WithField("port", relayPort).WithField("role", string(s.cfg.Record.Role)).
			Warn("group: relay dmsg listen failed")
	} else {
		s.relayDmsg = dmsgLis
		s.relayWG.Add(1)
		go s.acceptRelayOn(dmsgLis, "dmsg")
	}
	s.relayWG.Add(1)
	go s.bindRelaySkynet(relayPort)
}

// runHeartbeatLoop publishes HeartbeatMarker every interval until ctx ends. It goes through
// publishAs, so it also exercises the publisher. Errors are only logged.
func (s *Session) runHeartbeatLoop(ctx context.Context, interval time.Duration) {
	defer s.heartbeatWG.Done()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// Nobody to reassure, and each one would climb the feed's Root seq.
			if s.pub.Stats().ActiveConnections == 0 {
				continue
			}
			if err := s.publishAs(s.cfg.MyPK, HeartbeatMarker, time.Now().UTC()); err != nil {
				s.log.WithError(err).Debug("group: heartbeat publish failed")
			}
		}
	}
}

// openMember creates a member session. Dialing is left to Connect so the caller controls
// when it happens.
func openMember(cfg Config, log *logging.Logger) (*Session, error) {
	// The member's CXO node must use Record.Port, because CXO dials from the listen port and
	// ConnectPK must reach the owner's publisher, not the relay at Port+1.
	pub, err := cfg.newPublisher(treestore.PubConfig{
		BatchWindow: cfg.BatchWindow,
		Logger:      log,
		DataDir:     filepath.Join(cfg.DataDir, "group", cfg.Record.ID, "member"),
		DmsgPort:    cfg.Record.Port,
		// Every member publishes its own feed, so the allowlist is the full member set.
		SubscriberAllowlist: append([]cipher.PubKey(nil), cfg.Record.Members...),
		// Member-side throwaway node — pure cache, no durability
		// requirement at all.
		NoSyncCXDS: true,
		KeepRoots:  feedKeepRoots,
	})
	if err != nil {
		return nil, fmt.Errorf("group: Open member: build local node: %w", err)
	}
	sub, err := treestore.NewSubscriberOnNode(pub.Node(), cfg.Record.OwnerPK, cfg.subConfig(log))
	if err != nil {
		_ = pub.Close() //nolint:errcheck
		return nil, fmt.Errorf("group: Open member: attach subscriber: %w", err)
	}
	sub.SetPrefixes(subscribedPrefixes())
	relayCtx, relayCancel := context.WithCancel(context.Background())
	s := &Session{
		cfg: cfg, port: cfg.Record.Port, pub: pub, sub: sub, log: log,
		relayCtx: relayCtx, relayCancel: relayCancel,
		banned:            append([]cipher.PubKey(nil), cfg.Record.Banned...),
		muted:             append([]cipher.PubKey(nil), cfg.Record.Muted...),
		mutedSince:        copyMuteTimes(cfg.Record.MutedSince),
		readOnly:          cfg.Record.ReadOnly,
		readOnlySince:     cfg.Record.ReadOnlySince,
		mutationSeen:      copyWatermarks(cfg.Record.MutationSeen),
		peerSubs:          make(map[cipher.PubKey]*treestore.Subscriber),
		peerLastInboundNs: make(map[cipher.PubKey]*atomic.Int64),
		peerUpdateCount:   make(map[cipher.PubKey]*atomic.Uint64),
		dedup:             newRecentSet(inboxDedupCap),
	}
	s.gossipSeqResume()
	pub.OnRecovered(s.onRecovered)

	// Admins follow everyone and republish leaves, and non-admins follow admins plus a ring.
	// desiredPeerSubsForRole keeps this and SetAdminRoster in step.
	desired := desiredPeerSubsForRole(cfg.Record, cfg.MyPK, cfg.peerFanout())
	for peerPK := range desired {
		ps, err := treestore.NewSubscriberOnNode(pub.Node(), peerPK, cfg.subConfig(log))
		if err != nil {
			log.WithError(err).WithField("peer", peerPK.String()).
				Warn("group: member peer-sub create failed; will still receive owner-relayed messages")
			continue
		}
		// Subscribe to the same prefixes as openOwner does.
		ps.SetPrefixes(subscribedPrefixes())
		s.peerUpdateCount[peerPK] = new(atomic.Uint64)
		s.peerLastInboundNs[peerPK] = new(atomic.Int64)
		ps.OnUpdate(s.makePeerOnUpdate(peerPK))
		s.peerSubs[peerPK] = ps
	}
	// Seed lastInboundNs from LastMessageAt so a resumed session does not look stale at once.
	if !cfg.Record.LastMessageAt.IsZero() {
		s.lastInboundNs.Store(cfg.Record.LastMessageAt.UnixNano())
	}
	sub.OnUpdate(s.makeLegacySubOnUpdate())
	// Members listen on the relay port for join requests only, so an invite can name any admin.
	s.startRelayListeners(cfg.Record.Port + relayPortOffset)
	return s, nil
}

// connectSub dials a subscriber, over native TCP by PeerAddrs or else over dmsg by PK,
// and waits for its first Root.
func (s *Session) connectSub(ctx context.Context, sub *treestore.Subscriber, pk cipher.PubKey) error {
	if s.cfg.DmsgC == nil { // native-TCP mode
		addr := s.cfg.PeerAddrs[pk]
		if addr == "" {
			return fmt.Errorf("group: no TCP address configured for peer %s", pk)
		}
		return sub.ConnectAndWaitForRootTCP(ctx, addr)
	}
	return sub.ConnectAndWaitForRoot(ctx, pk)
}

// isSubscribeRejected reports an allowlist rejection, which should fail a join, unlike a
// transient dial error. It matches the unexported treestore error by message.
func isSubscribeRejected(err error) bool {
	return err != nil && strings.Contains(err.Error(), "subscribe rejected")
}

// Connect dials the owner's CXO node and subscribes. It does nothing for an owner or
// when already connected, and a success restarts the liveness window.
func (s *Session) Connect(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The legacy owner-feed subscriber, member sessions only. Connect is wrapped so that it
	// cannot block past ctx's deadline.
	var legacyErr error
	if s.sub != nil {
		done := make(chan error, 1)
		go func() { done <- s.connectSub(ctx, s.sub, s.cfg.Record.OwnerPK) }()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			if err != nil {
				// Keep going, or an offline owner would block every peer sub. A subscribe rejection is
				// still surfaced below.
				legacyErr = fmt.Errorf("group: Connect: %w", err)
				s.log.WithError(err).Debug("group: Connect: legacy owner-feed sub failed; continuing to peer subs")
			} else {
				// Only a successful Connect marks s.sub live. A failure must leave it stale for a retry.
				s.subLastInboundNs.Store(time.Now().UnixNano())
			}
		}
	}
	// Peer connects are best effort. Successes are counted so that freshness is not faked when
	// every one failed, which would stop the reconnect loop from retrying.
	s.peerSubsMu.RLock()
	peers := make(map[cipher.PubKey]*treestore.Subscriber, len(s.peerSubs))
	maps.Copy(peers, s.peerSubs)
	s.peerSubsMu.RUnlock()
	peerSuccessCount := 0
	now := time.Now().UnixNano()
	for pk, ps := range peers {
		// Bail out between peers if the outer deadline expired —
		// don't pile up more orphan goroutines than necessary.
		if err := ctx.Err(); err != nil {
			break
		}
		done := make(chan error, 1)
		pkLocal, psLocal := pk, ps
		go func() { done <- s.connectSub(ctx, psLocal, pkLocal) }()
		select {
		case <-ctx.Done():
			// ctx ended mid-Connect. The buffered channel lets the goroutine finish.
			return ctx.Err()
		case err := <-done:
			if err != nil {
				s.log.WithError(err).WithField("peer", pk.String()).
					Debug("group: Connect: peer-sub Connect failed; will retry on next reconnect tick")
				continue
			}
		}
		peerSuccessCount++
		// Bump per-peer lastInbound so a silent peer is retried even when others are active.
		s.peerSubsMu.RLock()
		a := s.peerLastInboundNs[pk]
		s.peerSubsMu.RUnlock()
		if a != nil {
			a.Store(now)
		}
	}
	// Bump the session only if something connected. A subscribe rejection is surfaced even then,
	// so that the join path's isSubscribeRejected check works.
	if legacyErr != nil && isSubscribeRejected(legacyErr) {
		return legacyErr
	}
	if (s.sub != nil && legacyErr == nil) || peerSuccessCount > 0 {
		s.lastInboundNs.Store(time.Now().UnixNano())
		return nil
	}
	// Nothing attached at all. Prefer the legacy error when there is one —
	// it names the owner, which is the more actionable diagnosis.
	if legacyErr != nil {
		return legacyErr
	}
	// An owner with no reachable peers must return an error, or tryReconnect never backs off.
	return fmt.Errorf("group: Connect: 0/%d peer-subs reachable", len(peers))
}

// LastInbound returns when any inbound CXO event was last seen, or zero if never.
// detectStaleAndReconnect and SubscriberAlive use it.
func (s *Session) LastInbound() time.Time {
	ns := s.lastInboundNs.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

// LegacySubLastInbound returns when the legacy s.sub last saw an event or connected.
// It is zero on owner sessions, and needed because s.sub is outside peerSubs.
func (s *Session) LegacySubLastInbound() time.Time {
	if s.sub == nil {
		return time.Time{}
	}
	ns := s.subLastInboundNs.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

// LegacySubPresent reports whether a legacy s.sub exists, so the stale check can skip
// sessions without one.
func (s *Session) LegacySubPresent() bool {
	return s.sub != nil
}

// PeerLastInbound returns when this peer's sub last saw inbound, or zero if never or if pk
// is unknown. It finds dead peerSubs that the session-wide signal hides.
func (s *Session) PeerLastInbound(pk cipher.PubKey) time.Time {
	s.peerSubsMu.RLock()
	a, ok := s.peerLastInboundNs[pk]
	s.peerSubsMu.RUnlock()
	if !ok {
		return time.Time{}
	}
	ns := a.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

// PeerPKs returns a sorted snapshot of the peers this session has a peerSub for.
func (s *Session) PeerPKs() []cipher.PubKey {
	s.peerSubsMu.RLock()
	defer s.peerSubsMu.RUnlock()
	out := make([]cipher.PubKey, 0, len(s.peerSubs))
	for k := range s.peerSubs {
		out = append(out, k)
	}
	// Sort by hex, since cipher.PubKey has no natural order.
	slices.SortFunc(out, func(a, b cipher.PubKey) int {
		return cmp.Compare(a.Hex(), b.Hex())
	})
	return out
}

// ReconnectPeer re-runs Connect on one peerSub and bumps its lastInbound only on success.
// An unknown pk is a no-op. It returns ctx.Err() if ctx ends first.
func (s *Session) ReconnectPeer(ctx context.Context, pk cipher.PubKey) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.peerSubsMu.RLock()
	ps := s.peerSubs[pk]
	a := s.peerLastInboundNs[pk]
	s.peerSubsMu.RUnlock()
	if ps == nil {
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- s.connectSub(ctx, ps, pk) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if err != nil {
			return err
		}
	}
	if a != nil {
		a.Store(time.Now().UnixNano())
	}
	return nil
}

// ReconnectLegacySub re-runs Connect on s.sub, a no-op if nil. Success bumps both liveness
// timestamps, or subscriber_alive would stay false until the next inbound.
func (s *Session) ReconnectLegacySub(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.sub == nil {
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- s.connectSub(ctx, s.sub, s.cfg.Record.OwnerPK) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if err != nil {
			return err
		}
	}
	now := time.Now().UnixNano()
	s.subLastInboundNs.Store(now)
	s.lastInboundNs.Store(now)
	return nil
}

// makePeerOnUpdate wraps onUpdate with per-peer lastInbound bookkeeping, since
// treestore.UpdateCallback does not say which peer fired.
func (s *Session) makePeerOnUpdate(pk cipher.PubKey) treestore.UpdateCallback {
	return func(events []treestore.UpdateEvent) {
		if len(events) > 0 {
			s.peerSubsMu.RLock()
			a := s.peerLastInboundNs[pk]
			c := s.peerUpdateCount[pk]
			s.peerSubsMu.RUnlock()
			if a != nil {
				a.Store(time.Now().UnixNano())
			}
			if c != nil {
				c.Add(1)
			}
		}
		s.onUpdate(events, pk)
	}
}

// PeerUpdateCounts returns a copy of the monotonic per-peer OnUpdate counts.
// It is empty on owner sessions.
func (s *Session) PeerUpdateCounts() map[cipher.PubKey]uint64 {
	s.peerSubsMu.RLock()
	defer s.peerSubsMu.RUnlock()
	if len(s.peerUpdateCount) == 0 {
		return nil
	}
	out := make(map[cipher.PubKey]uint64, len(s.peerUpdateCount))
	for pk, c := range s.peerUpdateCount {
		if c != nil {
			out[pk] = c.Load()
		}
	}
	return out
}

// makeLegacySubOnUpdate wraps onUpdate to bump subLastInboundNs, or a wedged s.sub could
// not be told from the peerSubs.
func (s *Session) makeLegacySubOnUpdate() treestore.UpdateCallback {
	return func(events []treestore.UpdateEvent) {
		if len(events) > 0 {
			s.subLastInboundNs.Store(time.Now().UnixNano())
		}
		s.onUpdate(events, s.cfg.Record.OwnerPK)
	}
}

// SubscriberAlive is computed, not stored. Owners are always true. Members are true only if
// not closed and the last inbound is within subscriberStaleThreshold.
func (s *Session) SubscriberAlive() bool {
	if s.sub == nil {
		return true // owner role
	}
	if s.closed.Load() {
		return false
	}
	last := s.LastInbound()
	if last.IsZero() {
		return false
	}
	return time.Since(last) <= subscriberStaleThreshold
}

// ID returns the group's UUID.
func (s *Session) ID() string { return s.cfg.Record.ID }

// Port returns the DMSG port this session uses.
func (s *Session) Port() uint16 { return s.port }

// SetMessageHandler registers (or replaces) the inbound-message
// callback. Pass nil to unregister.
func (s *Session) SetMessageHandler(h MessageHandler) {
	s.handler = h
}

// Send publishes a chat message, AES-256-GCM sealed for ModePrivate. The path stays
// plaintext.
func (s *Session) Send(text string) error {
	if s.pub == nil {
		return errors.New("group: Send: session has no publisher")
	}
	// Gate locally, or readers would drop the message with no explanation. Heartbeats bypass
	// this through publishAs, since a quieted group must still report liveness.
	if ok, why := s.CanPostText(text); !ok {
		return fmt.Errorf("%w: %s", ErrPostNotPermitted, why)
	}
	// Every role publishes on its own publisher. SubmitToOwner remains for old owners.
	return s.publishAs(s.cfg.MyPK, text, time.Now().UTC())
}

// Unsend deletes this session's own message at tsNano from the feed and so from subscriber
// replicas. It cannot reach members offline forever or clients that archived it.
func (s *Session) Unsend(tsNano int64) error {
	if s.pub == nil {
		return errors.New("group: Unsend: session has no publisher")
	}
	dayPath := messagePath(s.cfg.MyPK, time.Unix(0, tsNano), 0)
	if err := s.pub.PrunePrefix(dayPath[:strings.LastIndexByte(dayPath, '/')]); err != nil {
		return err
	}
	prefix := MessagePathPrefix + "/" + s.cfg.MyPK.Hex() + "/" + strconv.FormatInt(tsNano, 10)
	return s.pub.PrunePrefix(prefix)
}

// SetAllowlist updates both the publisher allowlist and the relay's member set, on every
// role. It returns evicted peers so the caller can clear (group, peer) state.
func (s *Session) SetAllowlist(members []cipher.PubKey) ([]cipher.PubKey, error) {
	if s.pub == nil {
		return nil, errors.New("group: SetAllowlist: session has no publisher")
	}
	snap := append([]cipher.PubKey(nil), members...)
	s.pub.SetAllowlist(append([]cipher.PubKey(nil), members...))
	s.membersMu.Lock()
	s.members = snap
	// The gossip reconciler edits this copy and persists it over the store.
	s.cfg.Record.Members = append([]cipher.PubKey(nil), members...)
	s.membersMu.Unlock()
	if s.cfg.Record.Role != RoleOwner {
		// Allowlist refreshed; the rest of this function is the owner's
		// follow-everyone rule.
		return nil, nil
	}

	// Keep the owner's peer subs in step with the new allowlist, excluding self.
	desired := make(map[cipher.PubKey]struct{}, len(snap))
	for _, pk := range snap {
		if pk == s.cfg.MyPK {
			continue
		}
		desired[pk] = struct{}{}
	}
	// evicted is returned so the Manager can clear backoff state, or a re-added peer would
	// inherit a stale window.
	var evicted []cipher.PubKey
	s.peerSubsMu.Lock()
	if s.peerSubs == nil {
		// A nil map means Close ran. Bail, or the add loop panics and leaks subscribers.
		s.peerSubsMu.Unlock()
		return nil, errSessionClosed
	}
	// Drop removed peers — close their subs while still holding the
	// lock so a racing Connect doesn't pick up a half-torn sub.
	for pk, ps := range s.peerSubs {
		if _, keep := desired[pk]; !keep {
			_ = ps.Close() //nolint:errcheck,gosec
			delete(s.peerSubs, pk)
			delete(s.peerLastInboundNs, pk)
			delete(s.peerUpdateCount, pk)
			evicted = append(evicted, pk)
		}
	}
	// Add new peers. They are dialed after the lock is released.
	added := make(map[cipher.PubKey]*treestore.Subscriber)
	for pk := range desired {
		if _, exists := s.peerSubs[pk]; exists {
			continue
		}
		ps, err := treestore.NewSubscriberOnNode(s.pub.Node(), pk, s.cfg.subConfig(s.log))
		if err != nil {
			s.log.WithError(err).WithField("peer", pk.String()).
				Warn("group: SetAllowlist: peer-sub create failed; will retry on next allowlist change")
			continue
		}
		ps.SetPrefixes(subscribedPrefixes())
		s.peerLastInboundNs[pk] = new(atomic.Int64)
		s.peerUpdateCount[pk] = new(atomic.Uint64)
		ps.OnUpdate(s.makePeerOnUpdate(pk))
		s.peerSubs[pk] = ps
		added[pk] = ps
	}
	s.peerSubsMu.Unlock()
	s.peerSubsDial(added, "SetAllowlist")
	return evicted, nil
}

// peerSubDialDelay delays the first dial to a new peer. Our dial overlapping the joiner's
// made both connects time out, and later ours reuses its conn.
const peerSubDialDelay = 5 * time.Second

// peerSubsDial connects each new peer subscriber on its own goroutine, so an
// unreachable member costs the caller and every peerSubsMu reader nothing.
func (s *Session) peerSubsDial(added map[cipher.PubKey]*treestore.Subscriber, caller string) {
	parent := s.relayCtx
	if parent == nil {
		parent = context.Background()
	}
	for pk, ps := range added {
		go func() {
			select {
			case <-parent.Done():
				return
			case <-time.After(peerSubDialDelay):
			}
			s.peerSubsMu.RLock()
			current := s.peerSubs[pk] == ps
			s.peerSubsMu.RUnlock()
			if !current {
				return
			}
			ctx, cancel := context.WithTimeout(parent, reconnectAttemptTimeout)
			defer cancel()
			if err := s.connectSub(ctx, ps, pk); err != nil {
				s.log.WithError(err).WithField("peer", pk.String()).
					Debugf("group: %s: peer-sub Connect failed; will retry on next reconnect tick", caller)
				return
			}
			s.peerSubsMu.RLock()
			a := s.peerLastInboundNs[pk]
			current = s.peerSubs[pk] == ps
			s.peerSubsMu.RUnlock()
			if current && a != nil {
				a.Store(time.Now().UnixNano())
			}
		}()
	}
}

// defaultPeerFanout is how many non-admins a non-admin follows besides the admins, so the
// group stays readable with no admin online. Two tolerates one peer offline.
const defaultPeerFanout = 2

// ringSuccessors picks the k candidates after self on the hex-sorted ring. All visors agree
// without coordination, load is even and the graph stays connected.
func ringSuccessors(candidates []cipher.PubKey, self cipher.PubKey, k int) []cipher.PubKey {
	if k <= 0 || len(candidates) == 0 {
		return nil
	}
	sorted := append([]cipher.PubKey(nil), candidates...)
	slices.SortFunc(sorted, func(a, b cipher.PubKey) int {
		return cmp.Compare(a.Hex(), b.Hex())
	})
	if k >= len(sorted) {
		return sorted
	}
	// Self is not in candidates, so the insertion point is our place on the ring.
	selfHex := self.Hex()
	start := sort.Search(len(sorted), func(i int) bool { return sorted[i].Hex() >= selfHex })
	out := make([]cipher.PubKey, 0, k)
	for i := range k {
		out = append(out, sorted[(start+i)%len(sorted)])
	}
	return out
}

// shouldMirrorLeaves is true for admins, and for members when backfill is on and fanout is
// nonzero. It reads under membersMu since the predicates copy the whole Record.
func (s *Session) shouldMirrorLeaves() bool {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	if s.cfg.Record.AdministeredBy(s.cfg.MyPK) {
		return true
	}
	return s.cfg.Record.PeerBackfillEnabled() && s.cfg.peerFanout() > 0
}

// desiredPeerSubsForRole returns the peers to subscribe to. Admins follow all, others admins
// plus a fanout ring. In a channel everyone follows only admins. Pure.
func desiredPeerSubsForRole(r Record, myPK cipher.PubKey, fanout int) map[cipher.PubKey]struct{} {
	if r.Channel() {
		out := make(map[cipher.PubKey]struct{}, len(r.Admins)+1)
		for _, pk := range r.Members {
			if pk != myPK && r.AdministeredBy(pk) {
				out[pk] = struct{}{}
			}
		}
		return out
	}
	iAmAdmin := r.AdministeredBy(myPK)
	// The group setting is the ceiling. With backfill off members must not follow each other.
	if !r.PeerBackfillEnabled() {
		fanout = 0
	}
	out := make(map[cipher.PubKey]struct{}, len(r.Members))
	var peers []cipher.PubKey
	for _, pk := range r.Members {
		if pk == myPK {
			continue
		}
		if iAmAdmin || r.AdministeredBy(pk) {
			out[pk] = struct{}{}
			continue
		}
		// Non-admin, and we are a non-admin: a fanout candidate.
		peers = append(peers, pk)
	}
	if iAmAdmin {
		return out // already following everyone
	}
	for _, pk := range ringSuccessors(peers, myPK, fanout) {
		out[pk] = struct{}{}
	}
	return out
}

// SetAdminRoster re-evaluates peerSubs for a new admin set (#2685) and returns evicted
// peers for state cleanup. No-op on owners. Errors only for a nil or closed session.
func (s *Session) SetAdminRoster(admins []cipher.PubKey) ([]cipher.PubKey, error) {
	if s == nil || s.pub == nil {
		return nil, errors.New("group: SetAdminRoster: nil session or no publisher attached")
	}
	// membersMu must cover both this write and the Record copy, as other code reads Record.
	// Keep dialing outside the lock, or every reconciler stalls.
	adminSnap := append([]cipher.PubKey(nil), admins...)
	s.membersMu.Lock()
	s.cfg.Record.Admins = adminSnap
	// s.members is the owner's live set and nil on members, which use cfg.Record.Members.
	r := s.cfg.Record
	if s.members != nil {
		r.Members = append([]cipher.PubKey(nil), s.members...)
	} else {
		r.Members = append([]cipher.PubKey(nil), s.cfg.Record.Members...)
	}
	s.membersMu.Unlock()
	desired := desiredPeerSubsForRole(r, s.cfg.MyPK, s.cfg.peerFanout())

	var evicted []cipher.PubKey
	s.peerSubsMu.Lock()
	if s.peerSubs == nil {
		// The session closed concurrently. Adding to the nil map would panic, as in SetAllowlist.
		s.peerSubsMu.Unlock()
		return nil, errSessionClosed
	}
	// Close dropped subs under the lock so a racing Connect cannot use a half-closed one.
	for pk, ps := range s.peerSubs {
		if _, keep := desired[pk]; !keep {
			_ = ps.Close() //nolint:errcheck,gosec
			delete(s.peerSubs, pk)
			delete(s.peerLastInboundNs, pk)
			delete(s.peerUpdateCount, pk)
			evicted = append(evicted, pk)
		}
	}
	// Add newly-desired peers. They are dialed after the lock is released.
	added := make(map[cipher.PubKey]*treestore.Subscriber)
	for pk := range desired {
		if _, exists := s.peerSubs[pk]; exists {
			continue
		}
		ps, err := treestore.NewSubscriberOnNode(s.pub.Node(), pk, s.cfg.subConfig(s.log))
		if err != nil {
			s.log.WithError(err).WithField("peer", pk.String()).
				Warn("group: SetAdminRoster: peer-sub create failed; will retry on next admin-roster change")
			continue
		}
		ps.SetPrefixes(subscribedPrefixes())
		s.peerLastInboundNs[pk] = new(atomic.Int64)
		s.peerUpdateCount[pk] = new(atomic.Uint64)
		ps.OnUpdate(s.makePeerOnUpdate(pk))
		s.peerSubs[pk] = ps
		added[pk] = ps
	}
	s.peerSubsMu.Unlock()
	s.peerSubsDial(added, "SetAdminRoster")
	return evicted, nil
}

// PublishRosterMutation signs and writes a mutation under RosterPathPrefix/<seq>. The caller
// must check roster authority. parentSeq 0 means no causal limit. It returns the seq.
func (s *Session) PublishRosterMutation(op RosterOp, peerPK cipher.PubKey, parentSeq uint64) (uint64, error) {
	return s.publishRosterMutationAt(op, peerPK, parentSeq, time.Now().UTC(), false)
}

// publishRosterMutationAt is PublishRosterMutation with a given issue time, for dating
// re-assertions, see assertionTimeLocked.
func (s *Session) publishRosterMutationAt(op RosterOp, peerPK cipher.PubKey, parentSeq uint64, at time.Time, repeat bool) (uint64, error) {
	if s == nil || s.pub == nil {
		return 0, errors.New("group: PublishRosterMutation: no live publisher")
	}
	m := RosterMutation{
		GroupID:   uuid.MustParse(s.cfg.Record.ID),
		Op:        op,
		PeerPK:    peerPK,
		ParentSeq: parentSeq,
		IssuedAt:  at.UTC(),
	}
	if err := SignRoster(&m, s.cfg.MySK); err != nil {
		return 0, fmt.Errorf("group: PublishRosterMutation: sign: %w", err)
	}
	body, err := MarshalRoster(m)
	if err != nil {
		return 0, fmt.Errorf("group: PublishRosterMutation: marshal: %w", err)
	}
	// On an encrypted group the envelope is sealed, so membership history is as private as chat.
	if body, err = s.sealGossipBody(body); err != nil {
		return 0, fmt.Errorf("group: PublishRosterMutation: seal: %w", err)
	}
	path, seq := s.rosterSeq.next(RosterPathPrefix, repeat)
	if err := s.pub.Put(path, body); err != nil {
		return 0, fmt.Errorf("group: PublishRosterMutation: Put %s: %w", path, err)
	}
	s.noteLocalMutation(familyRoster, peerPK, m.IssuedAt)
	return seq, nil
}

// PublishAdminMutation is PublishRosterMutation for promote and demote, under
// AdminPathPrefix/<seq> with s.adminSeq.
func (s *Session) PublishAdminMutation(op AdminOp, peerPK cipher.PubKey, parentSeq uint64) (uint64, error) {
	return s.publishAdminMutationAt(op, peerPK, parentSeq, time.Now().UTC(), false)
}

// publishAdminMutationAt is PublishAdminMutation with an explicit issue
// time, for the re-assertion path.
func (s *Session) publishAdminMutationAt(op AdminOp, peerPK cipher.PubKey, parentSeq uint64, at time.Time, repeat bool) (uint64, error) {
	if s == nil || s.pub == nil {
		return 0, errors.New("group: PublishAdminMutation: no live publisher")
	}
	m := AdminMutation{
		GroupID:   uuid.MustParse(s.cfg.Record.ID),
		Op:        op,
		PeerPK:    peerPK,
		ParentSeq: parentSeq,
		IssuedAt:  at.UTC(),
	}
	if err := SignAdmin(&m, s.cfg.MySK); err != nil {
		return 0, fmt.Errorf("group: PublishAdminMutation: sign: %w", err)
	}
	body, err := MarshalAdmin(m)
	if err != nil {
		return 0, fmt.Errorf("group: PublishAdminMutation: marshal: %w", err)
	}
	if body, err = s.sealGossipBody(body); err != nil {
		return 0, fmt.Errorf("group: PublishAdminMutation: seal: %w", err)
	}
	path, seq := s.adminSeq.next(AdminPathPrefix, repeat)
	if err := s.pub.Put(path, body); err != nil {
		return 0, fmt.Errorf("group: PublishAdminMutation: Put %s: %w", path, err)
	}
	s.noteLocalMutation(familyAdmin, peerPK, m.IssuedAt)
	return seq, nil
}

// Close tears down the subscriber, publisher and CXO node. It runs once and is safe to call
// concurrently, and later callers get the same error.
func (s *Session) Close() error {
	s.closeOnce.Do(func() { s.closeErr = s.doClose() })
	return s.closeErr
}

func (s *Session) doClose() error {
	var firstErr error
	// Mark closed first so a concurrent /status read sees a dead session.
	s.closed.Store(true)
	// Stop the owner-side heartbeat emitter (if running). No-op on
	// member sessions or when HeartbeatInterval=0 at Open time.
	if s.heartbeatCancel != nil {
		s.heartbeatCancel()
		s.heartbeatWG.Wait()
	}
	if s.relayCancel != nil {
		s.relayCancel()
	}
	// Do NOT nil s.relayDmsg, s.sub or s.pub. Readers are unguarded and would race, and a nil
	// s.sub would read as owner role in SubscriberAlive.
	if s.relayDmsg != nil {
		if err := s.relayDmsg.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.relayMu.Lock()
	skyLis := s.relaySkynet
	s.relaySkynet = nil
	s.relayMu.Unlock()
	if skyLis != nil {
		if err := skyLis.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.relayWG.Wait()
	if s.sub != nil {
		if err := s.sub.Close(); err != nil {
			firstErr = err
		}
	}
	// Close peer subs before the publisher so their Disconnect frames flush while the node is
	// alive.
	s.peerSubsMu.Lock()
	peers := s.peerSubs
	s.peerSubs = nil
	s.peerSubsMu.Unlock()
	for pk, ps := range peers {
		if err := ps.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		_ = pk
	}
	if s.pub != nil {
		if err := s.pub.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// acceptRelayOn serves member relay streams from one listener until Close, one goroutine
// per stream. transport only labels logs.
func (s *Session) acceptRelayOn(lis net.Listener, transport string) {
	defer s.relayWG.Done()
	for {
		c, err := lis.Accept()
		if err != nil {
			if s.relayCtx.Err() == nil {
				s.log.WithError(err).WithField("transport", transport).
					Debug("group: relay accept ended")
			}
			return
		}
		s.relayWG.Add(1)
		go func(c net.Conn) {
			defer s.relayWG.Done()
			defer c.Close() //nolint:errcheck
			s.handleRelay(c)
		}(c)
	}
}

// bindRelaySkynet waits for the SkywireNetworker, which registers after dmsg is up, then
// binds and accepts. It exits when relayCtx is canceled.
func (s *Session) bindRelaySkynet(port uint16) {
	defer s.relayWG.Done()
	addr := appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: s.cfg.MyPK,
		Port:   routing.Port(port),
	}
	backoff := 200 * time.Millisecond
	maxBackoff := 5 * time.Second
	for {
		if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err == nil {
			break
		}
		select {
		case <-s.relayCtx.Done():
			return
		case <-time.After(backoff):
			if backoff < maxBackoff {
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
		}
	}
	lis, err := appnet.ListenContext(s.relayCtx, addr)
	if err != nil {
		s.log.WithError(err).WithField("port", port).
			Warn("group: owner relay skynet listen failed")
		return
	}
	s.relayMu.Lock()
	if s.relayCtx.Err() != nil {
		s.relayMu.Unlock()
		_ = lis.Close() //nolint:errcheck
		return
	}
	s.relaySkynet = lis
	s.relayMu.Unlock()
	s.relayWG.Add(1)
	s.acceptRelayOn(lis, "skynet")
}

// handleRelay reads one RelayMessage, validates the sender and publishes it under the
// sender's PK.
func (s *Session) handleRelay(c net.Conn) {
	payload, err := message.ReadFirstFrame(c)
	if err != nil {
		s.log.WithError(err).Debug("group: relay read")
		return
	}
	// An empty kind is the legacy RelayMessage, which keeps older members compatible.
	var probe relayFrameProbe
	if err := json.Unmarshal(payload, &probe); err == nil && probe.Kind == frameKindJoinRequest {
		s.handleJoinRequest(c, payload)
		return
	}
	if probe.Kind == frameKindLeave {
		s.handleLeave(c, payload)
		return
	}
	// Only owners take chat submissions. A member signing another PK's text would produce a
	// leaf that every reader rejects.
	if s.cfg.Record.Role != RoleOwner {
		s.log.Debug("group: relay rejected: this session serves join requests only")
		return
	}
	var rm RelayMessage
	if err := json.Unmarshal(payload, &rm); err != nil {
		s.log.WithError(err).Debug("group: relay unmarshal")
		return
	}
	if rm.SenderPK == (cipher.PubKey{}) {
		s.log.Debug("group: relay rejected: empty sender PK")
		return
	}
	if pk, ok := remotePKOf(c); !ok || pk != rm.SenderPK {
		s.log.WithField("sender", rm.SenderPK.Hex()).
			Warn("group: relay rejected: the connection belongs to another key")
		return
	}
	if !s.isMember(rm.SenderPK) {
		s.log.WithField("sender", rm.SenderPK.Hex()).
			Warn("group: relay rejected: sender not in allowlist")
		return
	}
	// Relayed posts obey moderation too, or a muted member could bypass it through the owner.
	if ok, why := s.senderAllowedToPost(rm.SenderPK, rm.TS); !ok {
		s.log.WithField("sender", rm.SenderPK.Hex()).WithField("reason", why).
			Warn("group: relay rejected: sender restricted")
		return
	}
	if rm.TS.IsZero() {
		rm.TS = time.Now().UTC()
	}
	if why := s.leafPostBlock(Message{SenderPK: rm.SenderPK, TS: rm.TS, Text: rm.Text}); why != "" {
		s.log.WithField("sender", rm.SenderPK.Hex()).WithField("reason", why).
			Warn("group: relay rejected: not permitted")
		return
	}
	if err := s.publishAs(rm.SenderPK, rm.Text, rm.TS); err != nil {
		s.log.WithError(err).Debug("group: relay publish")
		return
	}
	// Ack only if MsgID is set, since older members cannot parse one. A failed ack write does
	// not undo the publish.
	if rm.MsgID != "" {
		ack := RelayAck{Ack: true, MsgID: rm.MsgID}
		body, err := json.Marshal(ack)
		if err != nil {
			s.log.WithError(err).Debug("group: relay ack marshal")
			return
		}
		if err := message.WriteFrame(c, body); err != nil {
			s.log.WithError(err).Debug("group: relay ack write")
		}
	}
}

// isMember reports whether pk is in the live s.members, not the stale cfg.Record.Members,
// which would reject peers added after Open.
func (s *Session) isMember(pk cipher.PubKey) bool {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return slices.Contains(s.members, pk)
}

// publishAs is the shared write path for own sends, heartbeats and owner relays. It writes
// to this session's publisher whatever senderPK is.
func (s *Session) publishAs(senderPK cipher.PubKey, text string, ts time.Time) error {
	if s.pub == nil {
		return errors.New("group: publish: session has no publisher")
	}
	msg := Message{SenderPK: senderPK, TS: ts}
	switch s.cfg.Record.Mode {
	case ModePublic:
		msg.Text = text
	case ModePrivate:
		// Read the key under the lock, since a rotation can land between sends.
		s.membersMu.RLock()
		key := append([]byte(nil), s.encryptionKeyLocked()...)
		s.membersMu.RUnlock()
		ct, nonce, err := Encrypt(key, []byte(text))
		if err != nil {
			return fmt.Errorf("group: publishAs: %w", err)
		}
		msg.Ciphertext = ct
		msg.Nonce = nonce
	}
	// Always signed with our SK. A relayed leaf with senderPK != MyPK therefore fails Verify,
	// on purpose, or the owner could forge messages as any member.
	if err := SignMessage(&msg, s.cfg.MySK); err != nil {
		return fmt.Errorf("group: publishAs: sign: %w", err)
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("group: publishAs: marshal: %w", err)
	}
	seq := s.seq.Add(1)
	// The senderPK in the path only keeps each publisher's seq counter from colliding.
	path := messagePath(senderPK, ts, seq)
	if text == HeartbeatMarker {
		// One leaf per publisher, overwritten: a heartbeat every 30 s would
		// otherwise add about 2,900 leaves a day to the feed for good.
		path = heartbeatPath(senderPK)
	}
	if err := s.pub.Put(path, body); err != nil {
		return fmt.Errorf("group: publishAs: put %q: %w", path, err)
	}
	// Count only landed leaves the key sealed, and not heartbeats, or idle groups would rotate
	// on a timer.
	if len(msg.Ciphertext) > 0 && text != HeartbeatMarker {
		s.msgsSealed.Add(1)
	}

	// Echo our sends to the local handler, except heartbeats. Do NOT bump lastInboundNs, or our
	// heartbeat keeps the session fresh and reconnect never fires.
	if text == HeartbeatMarker {
		return nil
	}
	if h := s.handler; h != nil {
		h(s.cfg.Record.ID, senderPK, Message{
			SenderPK: senderPK,
			Text:     text,
			TS:       ts,
		})
	}
	return nil
}

// SubmitToOwner sends through the owner's relay, skynet first and dmsg as fallback.
// It errors on owner sessions or if neither reaches the owner.
func (s *Session) SubmitToOwner(ctx context.Context, text string) error {
	if s.cfg.Record.Role != RoleMember {
		return errors.New("group: SubmitToOwner: only member-role sessions submit via relay")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	msgID := newRelayMsgID()
	rm := RelayMessage{SenderPK: s.cfg.MyPK, Text: text, TS: time.Now().UTC(), MsgID: msgID}
	body, err := json.Marshal(rm)
	if err != nil {
		return fmt.Errorf("group: SubmitToOwner: marshal: %w", err)
	}
	relayPort := s.cfg.Record.Port + relayPortOffset
	skyAddr := appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: s.cfg.Record.OwnerPK,
		Port:   routing.Port(relayPort),
	}
	if conn, dialErr := dialSkynetRelay(ctx, skyAddr); dialErr == nil {
		ackErr := writeAndReadAck(conn, body, msgID)
		_ = conn.Close() //nolint:errcheck
		if ackErr == nil {
			return nil
		}
		// Not fatal. The bytes were written but not confirmed, so the caller may treat it as sent.
		if errors.Is(ackErr, ErrRelayNoAck) {
			return ackErr
		}
		s.log.WithError(ackErr).Debug("group: SubmitToOwner: skynet write/ack failed, falling back to dmsg")
	} else {
		s.log.WithError(dialErr).Debug("group: SubmitToOwner: skynet dial failed, falling back to dmsg")
	}
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	dmsgAddr := dmsg.Addr{PK: s.cfg.Record.OwnerPK, Port: relayPort}
	stream, err := s.cfg.DmsgC.DialStream(dialCtx, dmsgAddr)
	if err != nil {
		return fmt.Errorf("group: SubmitToOwner: dial owner relay (dmsg): %w", err)
	}
	defer stream.Close() //nolint:errcheck
	if err := writeAndReadAck(stream, body, msgID); err != nil {
		if errors.Is(err, ErrRelayNoAck) {
			return err
		}
		return fmt.Errorf("group: SubmitToOwner: write (dmsg): %w", err)
	}
	return nil
}

// ErrRelayNoAck means the bytes were written but no ack came in time, so report it as sent
// but unconfirmed.
var ErrRelayNoAck = errors.New("group: relay: no ack within timeout (owner pre-ack or slow publish)")

// writeAndReadAck writes the frame and, if msgID is set, waits for the ack. It returns
// ErrRelayNoAck on a missing ack after a good write.
func writeAndReadAck(c net.Conn, body []byte, msgID string) error {
	if err := message.WriteFrame(c, body); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if msgID == "" {
		return nil
	}
	// The deadline is not reset because the caller closes the conn.
	if dl, ok := c.(interface{ SetReadDeadline(time.Time) error }); ok {
		_ = dl.SetReadDeadline(time.Now().Add(relayAckReadTimeout)) //nolint:errcheck
	}
	payload, err := message.ReadFrame(c)
	if err != nil {
		return ErrRelayNoAck
	}
	var ack RelayAck
	if err := json.Unmarshal(payload, &ack); err != nil {
		return ErrRelayNoAck
	}
	if !ack.Ack || ack.MsgID != msgID {
		return ErrRelayNoAck
	}
	return nil
}

// newRelayMsgID returns a random 64-bit hex ID that pairs a RelayMessage with its ack.
func newRelayMsgID() string {
	var buf [8]byte
	_, _ = cryptoRandRead(buf[:]) //nolint:errcheck // best-effort; tail of buf still random-enough for an id
	return fmt.Sprintf("%016x", binary.BigEndian.Uint64(buf[:]))
}

// dialSkynetRelay dials over skynet with a 15s deadline. The caller falls back to dmsg.
func dialSkynetRelay(ctx context.Context, addr appnet.Addr) (net.Conn, error) {
	if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err != nil {
		return nil, err
	}
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return appnet.DialContext(dialCtx, addr)
}

// Relay framing uses message.ReadFrame and message.WriteFrame from pkg/skychat/message.

// ReplayHistoryThrough passes the newest cap messages, ordered by TS, to handler. A
// mirroring session reads only its own feed. Bad leaves are skipped.
func (s *Session) ReplayHistoryThrough(handler MessageHandler, cap int) {
	if handler == nil || cap <= 0 {
		return
	}
	newest := &replayHeap{keys: make(map[string]struct{}, cap)}
	keys := s.decryptionKeys()
	removed := s.RemovedMessages()
	walk := func(path string, value []byte) bool { //nolint:unparam // Walk requires bool return; replay never stops early
		if strings.HasSuffix(path, "/heartbeat") {
			return true
		}
		key := dedupKey(path)
		if key == "" {
			key = path
		}
		if _, dup := newest.keys[key]; dup {
			return true
		}
		var msg Message
		if err := json.Unmarshal(value, &msg); err != nil {
			s.log.WithError(err).WithField("path", path).
				Debug("group: replay: undecodable leaf, skipping")
			return true
		}
		// The live path drops heartbeats in onUpdate; replay must not
		// resurrect them as chat, or let them displace real history.
		if Heartbeat(msg) {
			return true
		}
		if newest.Len() == cap && !msg.TS.After(newest.items[0].msg.TS) {
			return true
		}
		if s.cfg.Record.Mode == ModePrivate && len(msg.Ciphertext) > 0 {
			// Every key we hold, not just the current one — history
			// published before a rotation opens under a retired key.
			plain, dErr := decryptWithRing(keys, msg.Ciphertext, msg.Nonce)
			if dErr != nil {
				s.log.WithError(dErr).WithField("path", path).
					Debug("group: replay: decrypt failed, skipping")
				return true
			}
			msg.Text = string(plain)
			msg.Ciphertext = nil
			msg.Nonce = nil
		}
		if removedMessagesMatch(removed, msg.SenderPK, msg.TS.UnixNano(), func() (string, bool) { return msg.Text, true }) {
			return true
		}
		if newest.Len() == cap {
			delete(newest.keys, heap.Pop(newest).(replayItem).key)
		}
		heap.Push(newest, replayItem{key: key, msg: msg})
		newest.keys[key] = struct{}{}
		return true
	}
	walkBoth := func(walker func(prefix string, f func(path string, value []byte) bool)) {
		walker(MessagePathPrefix, walk)
		walker(MirrorPathPrefix, walk)
	}
	if s.pub != nil {
		walkBoth(s.pub.Walk)
	}
	if s.pub == nil || !s.shouldMirrorLeaves() {
		if s.sub != nil {
			walkBoth(s.sub.Walk)
		}
		s.peerSubsMu.RLock()
		peerSubs := make([]*treestore.Subscriber, 0, len(s.peerSubs))
		for _, ps := range s.peerSubs {
			peerSubs = append(peerSubs, ps)
		}
		s.peerSubsMu.RUnlock()
		for _, ps := range peerSubs {
			walkBoth(ps.Walk)
		}
	}
	out := newest.items
	slices.SortFunc(out, func(a, b replayItem) int {
		return a.msg.TS.Compare(b.msg.TS)
	})
	for _, d := range out {
		// After the walks, which hold the tree locks the slow mode check
		// takes again. The body is already plaintext here.
		if why := s.leafPostBlock(d.msg); why != "" {
			continue
		}
		handler(s.cfg.Record.ID, d.msg.SenderPK, d.msg)
	}
}

// replayItem is one message ReplayHistoryThrough keeps, under its dedupKey.
type replayItem struct {
	key string
	msg Message
}

// replayHeap is a min-heap by Message.TS of the newest messages seen.
type replayHeap struct {
	items []replayItem
	keys  map[string]struct{}
}

func (h *replayHeap) Len() int           { return len(h.items) }
func (h *replayHeap) Less(i, j int) bool { return h.items[i].msg.TS.Before(h.items[j].msg.TS) }
func (h *replayHeap) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *replayHeap) Push(x any)         { h.items = append(h.items, x.(replayItem)) }
func (h *replayHeap) Pop() any {
	last := h.items[len(h.items)-1]
	h.items = h.items[:len(h.items)-1]
	return last
}

// onUpdate decodes, decrypts and dispatches leaves from sourcePK's feed. Any non-empty
// batch counts as liveness. Undecodable leaves are dropped.
func (s *Session) onUpdate(events []treestore.UpdateEvent, sourcePK cipher.PubKey) {
	s.applyUpdates(events, false, sourcePK)
}

// onRecovered takes leaves restored from a peer. Own posts count here because no local echo
// will come, so the source is MyPK.
func (s *Session) onRecovered(events []treestore.UpdateEvent) {
	s.applyUpdates(events, true, s.cfg.MyPK)
}

func (s *Session) applyUpdates(events []treestore.UpdateEvent, ownToo bool, sourcePK cipher.PubKey) {
	if len(events) > 0 {
		s.lastInboundNs.Store(time.Now().UnixNano())
	}
	// Key rotations go first, because this same batch may need the new key to open its bodies
	// and governance envelopes. Roster and admin gossip applies even with no handler.
	for _, ev := range events {
		if ev.Value == nil {
			continue
		}
		if strings.HasPrefix(ev.Path, KeyPathPrefix+"/") {
			s.applyKeyLeaf(ev.Value)
		}
	}
	for _, ev := range events {
		if ev.Value == nil {
			continue
		}
		switch {
		case strings.HasPrefix(ev.Path, RosterPathPrefix+"/"):
			s.applyRosterLeaf(ev.Value)
		case strings.HasPrefix(ev.Path, AdminPathPrefix+"/"):
			s.applyAdminLeaf(ev.Value)
		case strings.HasPrefix(ev.Path, removalPathPrefix+"/"), strings.HasPrefix(ev.Path, pinPathPrefix+"/"):
			// Mirrored verbatim so the record spreads as far as the message. Readers check the issuer's
			// signature.
			if s.modLeafApply(ev.Value) && s.pub != nil && s.shouldMirrorLeaves() {
				if err := s.pub.Put(ev.Path, ev.Value); err != nil {
					s.log.WithError(err).WithField("path", ev.Path).Debug("group: mirroring a message remove record failed")
				}
			}
		case strings.HasPrefix(ev.Path, ModerationPathPrefix+"/"):
			s.applyModLeaf(ev.Value)
		}
	}
	h := s.handler
	if h == nil {
		return
	}
	for _, ev := range events {
		if ev.Value == nil {
			continue
		}
		// roster/admin/mod leaves were handled by the reconciler pre-pass above.
		if isGossipPath(ev.Path) {
			continue
		}
		// Dedup by path suffix. A leaf counts as seen only after passing every check, so a bad copy
		// does not hide the real one.
		key := dedupKey(ev.Path)
		if key != "" && s.dedup.Has(key) {
			continue
		}
		var msg Message
		if err := json.Unmarshal(ev.Value, &msg); err != nil {
			s.log.WithError(err).WithField("path", ev.Path).
				Debug("group: ignoring undecodable leaf")
			continue
		}
		// Reject unverified leaves. An unsigned one is accepted only on the named sender's own
		// feed, or any member could post as someone else.
		if err := VerifyMessage(msg); err != nil {
			if errors.Is(err, ErrLeafUnsignedLegacy) && msg.SenderPK == sourcePK {
				s.log.WithField("path", ev.Path).WithField("sender_pk", msg.SenderPK.String()).
					Debug("group: accepting unsigned legacy leaf from the feed's own owner")
				// Fall through — accept the leaf.
			} else {
				s.log.WithError(err).WithField("path", ev.Path).WithField("sender_pk", msg.SenderPK.String()).
					WithField("source_pk", sourcePK.String()).
					Debug("group: rejecting leaf with bad signature")
				continue
			}
		}
		// Moderation gate, after the signature check so the sender is authentic, and before the
		// republish so muted leaves are not mirrored. Heartbeats bypass it for liveness.
		if !Heartbeat(msg) {
			if ok, why := s.senderAllowedToPost(msg.SenderPK, msg.TS); !ok {
				s.log.WithField("path", ev.Path).WithField("sender_pk", msg.SenderPK.String()).
					WithField("reason", why).
					Debug("group: dropping leaf from restricted sender")
				continue
			}
			// Before the mirror below, so a removed message is never
			// served again from this feed. See message_remove.go.
			if s.leafRemoved(msg) {
				s.log.WithField("path", ev.Path).WithField("sender_pk", msg.SenderPK.String()).
					Debug("group: dropping leaf an admin removed")
				continue
			}
			// Member permissions and slow mode, also before the mirror so
			// an admin never republishes what readers would drop.
			if why := s.leafPostBlock(msg); why != "" {
				s.log.WithField("path", ev.Path).WithField("sender_pk", msg.SenderPK.String()).
					WithField("reason", why).
					Debug("group: dropping leaf the group's permissions do not allow")
				continue
			}
		}

		// Mirror the verified leaf verbatim for backfill, except our own and heartbeats. dedup
		// limits this to once per visor, and a failed Put must not block delivery.
		var (
			plain   []byte
			openErr error
		)
		if s.cfg.Record.Mode == ModePrivate {
			// The current key first, then every retired one: a peer may not have
			// the latest rotation yet, and older history has to open too.
			plain, openErr = decryptWithRing(s.decryptionKeys(), msg.Ciphertext, msg.Nonce)
		}
		if openErr != nil {
			s.log.WithError(openErr).WithField("path", ev.Path).
				Debug("group: keeping a message until a key arrives that opens it")
			// A heartbeat is replaced every 30 s, so it is not worth keeping.
			if ev.Path == heartbeatPath(msg.SenderPK) || !s.unreadLeafKeep(ev, ownToo, sourcePK) {
				continue
			}
		} else if key != "" && !s.dedup.Add(key) {
			continue // another copy got here first
		}
		if s.pub != nil && !Heartbeat(msg) && msg.SenderPK != s.cfg.MyPK && s.shouldMirrorLeaves() {
			if err := s.pub.Put(ev.Path, ev.Value); err != nil {
				s.log.WithError(err).WithField("path", ev.Path).WithField("sender_pk", msg.SenderPK.String()).
					Debug("group: peer-mirror put failed")
			}
		}
		if s.cfg.Record.Mode == ModePrivate {
			if openErr != nil {
				continue
			}
			msg.Text = string(plain)
			// Don't expose the ciphertext to handlers; they should
			// only see plaintext from this point.
			msg.Ciphertext = nil
			msg.Nonce = nil
		}
		// Heartbeats already counted as liveness above and are not chat, so do not deliver them.
		if Heartbeat(msg) {
			continue
		}
		// Skip our own messages, which admins republish back to us. The UI already shows them.
		if msg.SenderPK == s.cfg.MyPK && !ownToo {
			continue
		}
		h(s.cfg.Record.ID, msg.SenderPK, msg)
	}
}
