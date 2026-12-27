// Package group pkg/skychat/group/manager.go c3-app-chat
//
// Manager ties the bbolt Store to the live group sessions and their lifecycle, create,
// join, leave, delete, resume and send.
package group

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// Manager owns the persistent record set and live Session instances.
// Safe for concurrent use.
type Manager struct {
	store      *Store
	dmsgC      *dmsg.Client
	myPK       cipher.PubKey
	mySK       cipher.SecKey
	dataDir    string
	inMemoryDB bool
	log        *logging.Logger

	// portAlloc picks the DMSG port for a new owner-side group. Tests override it.
	portAlloc func() (uint16, error)

	onMessageMu sync.RWMutex
	onMessage   MessageHandler
	// onMessageRemoved is guarded by onMessageMu. See
	// SetMessageRemovedHandler.
	onMessageRemoved func(groupID string, rm RemovedMessage)

	// onJoinRequestNotify fires when a join request is queued (SetJoinRequestNotifier).
	onJoinRequestMu     sync.RWMutex
	onJoinRequestNotify func(JoinRequest)

	// pendingJoinLast rate-limits re-asks per group ID. Guarded by reconnectMu.
	pendingJoinLast map[string]time.Time

	// park leaves join frames on a dmsg-async inbox. See parked.go.
	parkMu sync.RWMutex
	park   Parker
	// joinMu serializes applyJoinResponse between the retry loop and
	// decisions fetched from the inbox.
	joinMu sync.Mutex

	mu       sync.RWMutex
	sessions map[string]*Session
	// leaving cancels the leave each group is still announcing. Under mu.
	leaving map[string]context.CancelFunc

	// heartbeatInterval is the owner-emit cadence forwarded to every
	// new owner-role Session via openLocked. Zero disables.
	heartbeatInterval time.Duration
	// peerFanout is this visor's cap on non-admin peer subscriptions,
	// passed through to every session. See ManagerConfig.PeerFanout.
	peerFanout int
	// memoryMessages is ManagerConfig.MemoryMessages.
	memoryMessages int
	// joinBucket throttles join attempts from PKs the group has never
	// admitted. Per-visor and in memory — see joincost.go.
	joinBucket *joinBucket
	// maxPending caps undecided join requests per group; zero takes
	// DefaultMaxPendingJoins.
	maxPending int

	// probe is the per-visor describe listeners that resolve short group addresses, reachable
	// without knowing a group's port (probe.go).
	probe probeListener

	// profileSrc is what this visor publishes on the describe port, nil for nothing
	// (profile.go).
	profileMu  sync.RWMutex
	profileSrc ProfileProvider

	// reconnect loop state — see runReconnectLoop.
	reconnectCtx    context.Context
	reconnectCancel context.CancelFunc
	reconnectWG     sync.WaitGroup
	reconnectMu     sync.Mutex
	reconnectState  map[string]*reconnectState // keyed by group ID
	// peerReconnectState is per-(group, peer) backoff, so one wedged peer cannot lock out the
	// others. Outer key is group ID, inner key peer PK.
	peerReconnectState map[string]map[cipher.PubKey]*reconnectState
}

// reconnectState is per-group failure backoff, so an unreachable owner is not hammered
// (runReconnectLoop).
type reconnectState struct {
	failures uint32
	// nextAttempt is set when backoff extends past the 30s tick, and the loop skips groups
	// until then.
	nextAttempt time.Time
}

// ManagerConfig wires a Manager.
type ManagerConfig struct {
	Store   *Store
	DmsgC   *dmsg.Client
	MyPK    cipher.PubKey
	MySK    cipher.SecKey
	DataDir string
	Logger  *logging.Logger

	// InMemoryDB keeps every session's CXO tree in memory, required for js/wasm. DataDir may
	// then be empty.
	InMemoryDB bool

	// Profile is the name and avatar served on the describe port. A nil provider answers
	// empty (profile.go).
	Profile ProfileProvider

	// HeartbeatInterval, when > 0, makes owner sessions emit heartbeats so members can detect
	// a stalled subscriber within about 3x. Zero disables.
	HeartbeatInterval time.Duration

	// PeerFanout caps non-admin peers followed per non-admin session. Zero is the default,
	// and negative opts out of peer backfill. See Config.PeerFanout.
	PeerFanout int

	// MemoryMessages is how many messages of each group feed stay in
	// memory when the store is on disk. See Config.MemoryMessages.
	MemoryMessages int

	// JoinBurst, JoinRefill and MaxPendingJoins tune the anti-flood gates. Zero takes the
	// defaults (joincost.go).
	JoinBurst       int
	JoinRefill      time.Duration
	MaxPendingJoins int
}

// DefaultHeartbeatInterval is the recommended owner heartbeat interval, giving about 90s
// stall detection.
const DefaultHeartbeatInterval = 30 * time.Second

// NewManager constructs a manager. Does not open any sessions; call
// Resume to bring up everything in the store.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Store == nil {
		return nil, errors.New("group: NewManager: Store required")
	}
	if cfg.DmsgC == nil {
		return nil, errors.New("group: NewManager: DmsgC required")
	}
	if cfg.DataDir == "" && !cfg.InMemoryDB {
		return nil, errors.New("group: NewManager: DataDir required (unless InMemoryDB)")
	}
	log := cfg.Logger
	if log == nil {
		log = logging.MustGetLogger("skychat-group-manager")
	}
	return &Manager{
		store:              cfg.Store,
		dmsgC:              cfg.DmsgC,
		myPK:               cfg.MyPK,
		mySK:               cfg.MySK,
		dataDir:            cfg.DataDir,
		inMemoryDB:         cfg.InMemoryDB,
		log:                log,
		portAlloc:          defaultPortAlloc,
		sessions:           make(map[string]*Session),
		leaving:            make(map[string]context.CancelFunc),
		heartbeatInterval:  cfg.HeartbeatInterval,
		peerFanout:         cfg.PeerFanout,
		memoryMessages:     cfg.MemoryMessages,
		joinBucket:         newJoinBucket(cfg.JoinBurst, cfg.JoinRefill),
		maxPending:         cfg.MaxPendingJoins,
		reconnectState:     make(map[string]*reconnectState),
		peerReconnectState: make(map[string]map[cipher.PubKey]*reconnectState),
		pendingJoinLast:    make(map[string]time.Time),
		profileSrc:         cfg.Profile,
	}, nil
}

// SetMessageHandler installs the inbound callback. Propagated to
// every live Session.
func (m *Manager) SetMessageHandler(h MessageHandler) {
	m.onMessageMu.Lock()
	m.onMessage = h
	m.onMessageMu.Unlock()
	m.mu.RLock()
	for _, s := range m.sessions {
		s.SetMessageHandler(h)
	}
	m.mu.RUnlock()
}

// persistRoster returns a callback that saves the converged roster so it survives restart.
// It is best-effort and only logs failures (#3426).
func (m *Manager) persistRoster(id string) func(members, admins []cipher.PubKey) {
	return func(members, admins []cipher.PubKey) {
		if err := m.store.SetRoster(id, members, admins); err != nil {
			m.log.WithError(err).WithField("id", id).Debug("group: persistRoster: store put failed")
		}
	}
}

// CreateOption adjusts a group at create time.
type CreateOption func(*Record)

// WithPeerBackfill sets whether any member, or only admins, may serve history. It is
// enabled by default (Record.PeerBackfillDisabled).
func WithPeerBackfill(enabled bool) CreateOption {
	return func(r *Record) { r.PeerBackfillDisabled = !enabled }
}

// WithListed opts the group into the visor's catalog. It is off by default, since the
// catalog turns one key into a list (Record.Listed).
func WithListed(listed bool) CreateOption {
	return func(r *Record) { r.Listed = listed }
}

// Create makes and persists an owner-side group, opens its publisher and returns the
// Record for building the invite.
func (m *Manager) Create(name string, kind Kind, initialMembers []cipher.PubKey, opts ...CreateOption) (Record, error) {
	if name == "" {
		return Record{}, errors.New("group: Create: name required")
	}
	if !kind.IsValid() {
		return Record{}, fmt.Errorf("group: Create: invalid kind %q", kind)
	}
	mode := modeForKind(kind)
	port, err := m.portAlloc()
	if err != nil {
		return Record{}, fmt.Errorf("group: Create: port: %w", err)
	}
	r := Record{
		ID:        uuid.NewString(),
		Name:      name,
		OwnerPK:   m.myPK,
		Port:      port,
		Mode:      mode,
		Kind:      kind,
		Members:   uniqueWithSelf(m.myPK, initialMembers),
		Role:      RoleOwner,
		Status:    StatusActive,
		CreatedAt: time.Now().UTC(),
		JoinedAt:  time.Now().UTC(),
	}
	if mode == ModePrivate {
		key, err := GenerateAESKey()
		if err != nil {
			return Record{}, err
		}
		r.AESKey = key
	}
	// Creator's choices last, so an option can override a derived default.
	for _, opt := range opts {
		if opt != nil {
			opt(&r)
		}
	}
	if err := m.store.Put(r); err != nil {
		return Record{}, fmt.Errorf("group: Create: store: %w", err)
	}
	if _, err := m.openLocked(r); err != nil {
		_ = m.store.Delete(r.ID) //nolint:errcheck
		return Record{}, err
	}
	return r, nil
}

// Join asks the group for admission from an invite. It wraps RequestJoin, which falls
// back to the legacy subscribe for older groups.
func (m *Manager) Join(inv Invite) (Record, error) {
	return m.RequestJoin(inv, "")
}

// Leave tears down the session, marks the record terminal and asks an admin in the
// background to drop us. It is idempotent.
func (m *Manager) Leave(id string) error {
	if r, ok, err := m.store.Get(id); err == nil && ok && !r.Status.Terminal() && !r.FoundedBy(m.myPK) {
		ctx, cancel := context.WithTimeout(context.Background(), leaveAnnounceTimeout)
		m.mu.Lock()
		m.leaving[id] = cancel
		m.mu.Unlock()
		go func() {
			defer cancel()
			if err := AnnounceLeave(ctx, m.dmsgC, r.ID, r.AdmissionTargets(m.myPK), r.Port); err != nil {
				m.log.WithError(err).WithField("id", r.ID).Info("group: leave: no admin took this visor off the roster")
			}
		}()
	}
	return m.terminate(id, StatusLeft)
}

// leaveAnnounceTimeout bounds how long a leave keeps asking admins.
const leaveAnnounceTimeout = time.Minute

// stopLeaving cancels a leave id is still announcing, so a quick rejoin
// is not undone by it.
func (m *Manager) stopLeaving(id string) {
	m.mu.Lock()
	cancel := m.leaving[id]
	delete(m.leaving, id)
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// leaveHandler takes a member that asked to leave off the roster, when
// this visor is an admin. A key that is no member any more is already off.
func (m *Manager) leaveHandler(id string) LeaveHandler {
	return func(pk cipher.PubKey) bool {
		r, ok, err := m.store.Get(id)
		if err != nil || !ok || !r.AdministeredBy(m.myPK) || r.FoundedBy(pk) {
			return false
		}
		if !containsPK(r.Members, pk) {
			return true
		}
		if _, err := m.RemoveMember(id, pk); err != nil {
			m.log.WithError(err).WithField("id", id).Debug("group: leave: remove failed")
			return false
		}
		return true
	}
}

// Delete revokes a group and tears it down. Only admins (AdministeredBy) may, and other
// members get an error and should Leave.
func (m *Manager) Delete(id string) error {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return fmt.Errorf("group: Delete: get: %w", err)
	}
	if !ok {
		return nil // already gone — idempotent, matches terminate's contract
	}
	if !r.AdministeredBy(m.myPK) {
		return errors.New("group: Delete: only admins can revoke a group; use Leave to depart")
	}
	return m.terminate(id, StatusRevoked)
}

func (m *Manager) terminate(id string, status Status) error {
	// Drop the anti-flood bucket for a group we're done with, so its map
	// doesn't accumulate entries for IDs that no longer exist.
	defer m.joinBucket.forget(id)
	r, ok, err := m.store.Get(id)
	if err != nil {
		return fmt.Errorf("group: terminate: get %s: %w", id, err)
	}
	if !ok {
		return nil // already gone
	}
	m.mu.Lock()
	sess, live := m.sessions[id]
	if live {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	if live {
		_ = sess.Close() //nolint:errcheck
	}
	// Drop this group's per-peer reconnect state, which would otherwise linger until restart.
	m.reconnectMu.Lock()
	delete(m.reconnectState, id)
	delete(m.peerReconnectState, id)
	delete(m.pendingJoinLast, id)
	m.reconnectMu.Unlock()
	// Delete the approval queue, or a rejoin of the same ID would resurface stale requests.
	if err := m.store.DeleteJoinRequests(id); err != nil {
		m.log.WithError(err).WithField("id", id).
			Debug("group: terminate: clearing join requests failed")
	}
	_ = m.store.SetStatus(r.ID, status) //nolint:errcheck
	return nil
}

// SendToGroup publishes text to our own feed of the group, which the others follow.
// The sender sees it in its own inbox too.
func (m *Manager) SendToGroup(ctx context.Context, id, text string) error {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("group: SendToGroup: no live session for %s", id)
	}
	if err := sess.Send(text); err != nil {
		// No fallback over the owner: a message it signs for somebody else is
		// dropped by every other member, so it must not be reported as sent.
		return err
	}
	_ = ctx //nolint:staticcheck // part of the signature callers use

	_ = m.store.MarkMessage(id, time.Now().UTC()) //nolint:errcheck
	return nil
}

// Unsend removes our message at tsNano from the group, and CXO replication spreads it.
// It errors without a live session.
func (m *Manager) Unsend(id string, tsNano int64) error {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("group: Unsend: no live session for %s", id)
	}
	return sess.Unsend(tsNano)
}

// AddMember (owner) extends the allowlist + persisted member list.
// Returns the updated record so the caller can re-issue the invite.
func (m *Manager) AddMember(id string, pk cipher.PubKey) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: AddMember: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: AddMember: no record for %s", id)
	}
	// Adding members needs admin (AdministeredBy), not the owner Role.
	if !r.AdministeredBy(m.myPK) {
		return Record{}, errors.New("group: AddMember: only admins can edit roster")
	}
	if slices.Contains(r.Members, pk) {
		return r, nil // already present, idempotent
	}
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if live {
		// Before the store write: a leave that finds the member back on the
		// roster must also find when it came back. See handleLeave.
		sess.noteLocalMutation(familyRoster, pk, time.Now().UTC())
	}
	r, err = m.store.change(id, func(r *Record) {
		if !slices.Contains(r.Members, pk) {
			r.Members = append(r.Members, pk)
		}
	})
	if err != nil {
		return Record{}, fmt.Errorf("group: AddMember: store: %w", err)
	}
	if live {
		// AddMember only adds, but still clear evicted peers' backoff so every SetAllowlist
		// caller does.
		evicted, _ := sess.SetAllowlist(r.Members) //nolint:errcheck
		for _, pk := range evicted {
			m.peerReconnectClear(id, pk)
		}
		// Publish a signed RosterMutation so others learn of the change. It is best-effort, and
		// calling AddMember again retries (#2636).
		if _, err := sess.PublishRosterMutation(RosterOpAdd, pk, 0); err != nil {
			m.log.WithError(err).WithField("id", id).WithField("peer", pk.String()).
				Debug("group: AddMember: gossip emit failed; local state still consistent")
		}
	}
	return r, nil
}

// PromoteAdmin adds pk to Admins, callable by any admin and idempotent. It does not add
// membership, so call AddMember for that.
func (m *Manager) PromoteAdmin(id string, pk cipher.PubKey) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: PromoteAdmin: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: PromoteAdmin: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, errors.New("group: PromoteAdmin: only admins can promote")
	}
	if pk == (cipher.PubKey{}) {
		return Record{}, errors.New("group: PromoteAdmin: pk required")
	}
	if r.AdministeredBy(pk) {
		return r, nil // already admin (founder OR explicit) — idempotent
	}
	r, err = m.store.change(id, func(r *Record) {
		if !slices.Contains(r.Admins, pk) {
			r.Admins = append(r.Admins, pk)
		}
		r.EnsureFounderInAdmins()
	})
	if err != nil {
		return Record{}, fmt.Errorf("group: PromoteAdmin: store: %w", err)
	}
	// Gossip the promotion, or members' reconcilers would reject the new admin's mutations
	// (#2636).
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if live {
		// Peer subscriptions depend on the admin set, so update the live session. It is
		// best-effort (#2685).
		if _, sarErr := sess.SetAdminRoster(append([]cipher.PubKey(nil), r.Admins...)); sarErr != nil {
			m.log.WithError(sarErr).WithField("id", id).WithField("peer", pk.String()).
				Debug("group: PromoteAdmin: SetAdminRoster failed; live session may be slow to pick up the new admin's feed until next reconnect tick")
		}
		if _, err := sess.PublishAdminMutation(AdminOpPromote, pk, 0); err != nil {
			m.log.WithError(err).WithField("id", id).WithField("peer", pk.String()).
				Debug("group: PromoteAdmin: gossip emit failed; local state still consistent")
		}
	}
	return r, nil
}

// DemoteAdmin removes pk from Admins, callable by admins. It refuses the founder, the
// recovery anchor, and is a no-op for a non-admin.
func (m *Manager) DemoteAdmin(id string, pk cipher.PubKey) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: DemoteAdmin: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: DemoteAdmin: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, errors.New("group: DemoteAdmin: only admins can demote")
	}
	if pk == (cipher.PubKey{}) {
		return Record{}, errors.New("group: DemoteAdmin: pk required")
	}
	if r.FoundedBy(pk) {
		return Record{}, errors.New("group: DemoteAdmin: cannot demote the founder")
	}
	if !slices.Contains(r.Admins, pk) {
		return r, nil // nothing to do — pk wasn't in the explicit Admins slice
	}
	r, err = m.store.change(id, func(r *Record) {
		r.Admins = removePK(r.Admins, pk)
		r.EnsureFounderInAdmins()
	})
	if err != nil {
		return Record{}, fmt.Errorf("group: DemoteAdmin: store: %w", err)
	}
	// Federated gossip emit (step 2 of #2636 RFC). See PromoteAdmin.
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if live {
		// A demote means non-admins must drop their peerSub to that PK (SetAdminRoster, #2685).
		if _, sarErr := sess.SetAdminRoster(append([]cipher.PubKey(nil), r.Admins...)); sarErr != nil {
			m.log.WithError(sarErr).WithField("id", id).WithField("peer", pk.String()).
				Debug("group: DemoteAdmin: SetAdminRoster failed; live session may continue subscribing to the demoted PK until next admin-roster change")
		}
		if _, err := sess.PublishAdminMutation(AdminOpDemote, pk, 0); err != nil {
			m.log.WithError(err).WithField("id", id).WithField("peer", pk.String()).
				Debug("group: DemoteAdmin: gossip emit failed; local state still consistent")
		}
	}
	return r, nil
}

// resumeReplayMessageCap bounds history replayed per group on Resume, so a long group
// does not flood the inbox at startup.
const resumeReplayMessageCap = 100

// Resume reopens every non-terminal session, replaying recent messages. It skips
// awaiting-approval ones, which retryPendingJoins handles.
func (m *Manager) Resume() error {
	all, err := m.store.List()
	if err != nil {
		return fmt.Errorf("group: Resume: list: %w", err)
	}
	for _, r := range all {
		if r.Status.Terminal() || r.Status == StatusAwaitingApproval {
			continue
		}
		if _, err := m.openLocked(r); err != nil {
			m.log.WithError(err).WithField("id", r.ID).
				Warn("group: Resume: skipping session")
			continue
		}
		if r.Role == RoleMember {
			m.mu.RLock()
			sess := m.sessions[r.ID]
			m.mu.RUnlock()
			// Bound each attempt so one unreachable owner cannot stall Resume at startup.
			resumeCtx, cancel := context.WithTimeout(context.Background(), reconnectAttemptTimeout)
			err := sess.Connect(resumeCtx)
			cancel()
			if err != nil {
				m.log.WithError(err).WithField("id", r.ID).
					Warn("group: Resume: member subscribe connect (will retry in background)")
				// Mark pending, and runReconnectLoop retries with backoff until the owner is reachable.
				_ = m.store.SetStatusUnlessTerminal(r.ID, StatusPending) //nolint:errcheck
			}
		}
		m.replaySessionHistory(r.ID)
	}
	m.startReconnectLoop()
	// Always bind the describe port, or a group created after startup would have a dead short
	// address until restart.
	m.StartProbeListener()
	return nil
}

// reconnectInterval is the base reconnect cadence, short enough to heal a peer restart
// without hammering an unreachable owner.
const reconnectInterval = 30 * time.Second

// reconnectWarmupInterval is used while a peer has never connected and is within
// reconnectBackoffFailures1 failures, so late joiners converge fast.
const reconnectWarmupInterval = 3 * time.Second

// subscriberStaleThreshold is the LastInbound lag, about 3 owner heartbeats, past which a
// session is stale. Used by SubscriberAlive and detectStaleAndReconnect.
const subscriberStaleThreshold = 100 * time.Second

// reconnectAttemptTimeout bounds each per-peer Connect. It must cover a cold dmsg dial,
// noise handshake and subscribe, which 5s often did not.
const reconnectAttemptTimeout = 15 * time.Second

// Backoff thresholds, consecutive failures after which a group's nextAttempt is pushed
// out.
const (
	reconnectBackoffFailures1 = 10
	reconnectBackoffInterval1 = 5 * time.Minute
	reconnectBackoffFailures2 = 30
	reconnectBackoffInterval2 = 30 * time.Minute
)

// startReconnectLoop starts the goroutine retrying failed Connects. A second call is a
// no-op.
func (m *Manager) startReconnectLoop() {
	m.reconnectMu.Lock()
	if m.reconnectCtx != nil {
		m.reconnectMu.Unlock()
		return
	}
	m.reconnectCtx, m.reconnectCancel = context.WithCancel(context.Background())
	m.reconnectMu.Unlock()
	m.reconnectWG.Add(1)
	go m.runReconnectLoop(m.reconnectCtx)
}

// runReconnectLoop reconnects sessions whose LastInbound is stale. It never changes
// Status, which is configuration state only.
func (m *Manager) runReconnectLoop(ctx context.Context) {
	defer m.reconnectWG.Done()
	// Tick fast while any peer is warming up, else at reconnectInterval. A single timer lets
	// the interval change per pass.
	interval := reconnectWarmupInterval
	t := time.NewTimer(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.detectStaleAndReconnect(ctx)
		// Re-ask groups holding us in approval. pendingJoinShouldAttempt rate-limits it apart
		// from the loop cadence.
		m.retryPendingJoins(ctx)
		// Re-key groups whose key has aged or volumed out.
		m.rotateDueKeys(time.Now().UTC())
		if m.hasWarmingPeer() {
			interval = reconnectWarmupInterval
		} else if interval < reconnectInterval {
			if interval *= 2; interval > reconnectInterval {
				interval = reconnectInterval
			}
		}
		t.Reset(interval)
	}
}

// hasWarmingPeer reports whether a session has a never-connected peer still within
// reconnectBackoffFailures1, so a dead peer cannot pin the fast cadence.
func (m *Manager) hasWarmingPeer() bool {
	records, err := m.store.List()
	if err != nil {
		return false
	}
	for _, r := range records {
		if r.Status != StatusActive && r.Status != StatusPending {
			continue
		}
		m.mu.RLock()
		sess := m.sessions[r.ID]
		m.mu.RUnlock()
		if sess == nil {
			continue
		}
		for _, pk := range sess.PeerPKs() {
			if !sess.PeerLastInbound(pk).IsZero() {
				continue // already attached
			}
			if m.peerReconnectFailures(r.ID, pk) < reconnectBackoffFailures1 {
				return true
			}
		}
	}
	return false
}

// peerReconnectFailures returns the recorded consecutive-failure count for a
// (group, peer) reconnect entry, or 0 if none is tracked yet.
func (m *Manager) peerReconnectFailures(id string, pk cipher.PubKey) uint32 {
	m.reconnectMu.Lock()
	defer m.reconnectMu.Unlock()
	if peers, ok := m.peerReconnectState[id]; ok {
		if st, ok := peers[pk]; ok {
			return st.failures
		}
	}
	return 0
}

// detectStaleAndReconnect reconnects stale peerSubs per peer, falling back to the
// session-wide LastInbound with no peerSubs. It does not change Record.Status.
func (m *Manager) detectStaleAndReconnect(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	records, err := m.store.List()
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, r := range records {
		// Check Active and Pending records. Terminal ones mean the operator left.
		if r.Status != StatusActive && r.Status != StatusPending {
			continue
		}
		m.mu.RLock()
		sess := m.sessions[r.ID]
		m.mu.RUnlock()
		if sess == nil {
			continue
		}
		peers := sess.PeerPKs()
		if len(peers) == 0 {
			// With no peerSubs (legacy paths), fall back to the session-wide signal.
			last := sess.LastInbound()
			var lag time.Duration
			var reason string
			if last.IsZero() {
				lag = subscriberStaleThreshold + time.Second
				reason = "no inbound seen"
			} else {
				lag = now.Sub(last)
				reason = "last_inbound lag"
			}
			if lag <= subscriberStaleThreshold {
				m.promoteIfRecovered(r)
				continue
			}
			m.log.WithField("id", r.ID).
				WithField("lag", lag.Round(time.Second).String()).
				WithField("reason", reason).
				WithField("status", string(r.Status)).
				Debug("group: session stale; kicking reconnect (legacy session-wide path)")
			if !m.reconnectShouldAttempt(r.ID, now) {
				continue
			}
			m.tryReconnect(ctx, sess, r.ID)
			continue
		}
		// Read the clock once, so all peers are compared against the same now.
		var stalePeers []cipher.PubKey
		for _, pk := range peers {
			last := sess.PeerLastInbound(pk)
			var lag time.Duration
			if last.IsZero() {
				lag = subscriberStaleThreshold + time.Second
			} else {
				lag = now.Sub(last)
			}
			if lag > subscriberStaleThreshold {
				stalePeers = append(stalePeers, pk)
			}
		}
		// Check s.sub separately. It is outside peerSubs, so it can be wedged while every
		// peerSub is alive (#2606).
		legacySubStale := false
		if sess.LegacySubPresent() {
			last := sess.LegacySubLastInbound()
			var lag time.Duration
			if last.IsZero() {
				lag = subscriberStaleThreshold + time.Second
			} else {
				lag = now.Sub(last)
			}
			legacySubStale = lag > subscriberStaleThreshold
		}
		// One fresh feed, the owner's or any peer's, means messages arrive.
		// Members who are offline stay stale and must not hold the status.
		freshPeer := len(stalePeers) < len(peers)
		freshOwnerFeed := sess.LegacySubPresent() && !legacySubStale
		if freshPeer || freshOwnerFeed {
			m.promoteIfRecovered(r)
		}
		if len(stalePeers) == 0 && !legacySubStale {
			continue
		}
		// The per-peer path skips the session backoff, or one wedged peer would suppress every
		// peer's reconnect.
		if len(stalePeers) > 0 {
			m.log.WithField("id", r.ID).
				WithField("stale_peers", len(stalePeers)).
				WithField("total_peers", len(peers)).
				WithField("status", string(r.Status)).
				Debug("group: per-peer stale; kicking per-peer reconnects")
			m.tryReconnectPeers(ctx, sess, r.ID, stalePeers)
		}
		// s.sub failures feed the session backoff, so this path stays gated by it.
		if legacySubStale {
			if !m.reconnectShouldAttempt(r.ID, now) {
				continue
			}
			m.log.WithField("id", r.ID).
				WithField("status", string(r.Status)).
				Debug("group: legacy s.sub stale; kicking owner-feed reconnect")
			m.tryReconnectLegacySub(ctx, sess, r.ID)
		}
	}
}

// promoteIfRecovered marks a pending group active once one of its subscribers is
// fresh again. The subscriber's own watchdog can recover without this loop.
func (m *Manager) promoteIfRecovered(r Record) {
	if r.Status != StatusPending {
		return
	}
	if err := m.store.SetStatusUnlessTerminal(r.ID, StatusActive); err != nil {
		m.log.WithError(err).WithField("id", r.ID).
			Warn("group: reconnect: SetStatus active failed")
		return
	}
	m.log.WithField("id", r.ID).Info("group: reconnect: feed fresh, group active")
}

// tryReconnect runs one bounded Connect. Success clears failures and sets StatusActive,
// and failure adds backoff.
func (m *Manager) tryReconnect(ctx context.Context, sess *Session, id string) {
	m.log.WithField("id", id).Debug("group: reconnect: attempting subscribe")
	// The deadline reaches ps.Connect, so a timeout does not orphan a blocked Connect.
	timeoutCtx, cancel := context.WithTimeout(ctx, reconnectAttemptTimeout)
	defer cancel()
	err := sess.Connect(timeoutCtx)
	if err == nil {
		m.reconnectMu.Lock()
		delete(m.reconnectState, id)
		m.reconnectMu.Unlock()
		if sErr := m.store.SetStatusUnlessTerminal(id, StatusActive); sErr != nil {
			m.log.WithError(sErr).WithField("id", id).
				Warn("group: reconnect: SetStatus active failed")
		}
		m.log.WithField("id", id).Info("group: reconnect: subscribe restored")
		return
	}
	m.reconnectRecordFailure(id, err)
}

// tryReconnectPeers reconnects stale peers at once, so offline members do not delay an
// online one. Any success clears the session's failures.
func (m *Manager) tryReconnectPeers(ctx context.Context, sess *Session, id string, peers []cipher.PubKey) {
	now := time.Now().UTC()
	var (
		attempts  sync.WaitGroup
		recovered atomic.Bool
	)
	for _, pk := range peers {
		if ctx.Err() != nil {
			break
		}
		if !m.peerReconnectShouldAttempt(id, pk, now) {
			m.log.WithField("id", id).WithField("peer", pk.String()).
				Debug("group: reconnect: peer in backoff window, skipping this tick")
			continue
		}
		attempts.Go(func() {
			m.log.WithField("id", id).WithField("peer", pk.String()).
				Debug("group: reconnect: attempting peer subscribe")
			attemptCtx, cancel := context.WithTimeout(ctx, reconnectAttemptTimeout)
			defer cancel()
			if err := sess.ReconnectPeer(attemptCtx, pk); err != nil {
				m.peerReconnectRecordFailure(id, pk, err)
				return
			}
			recovered.Store(true)
			m.peerReconnectClear(id, pk)
			m.log.WithField("id", id).WithField("peer", pk.String()).
				Info("group: reconnect: peer subscribe restored")
		})
	}
	attempts.Wait()
	if !recovered.Load() {
		return
	}
	m.reconnectMu.Lock()
	delete(m.reconnectState, id)
	m.reconnectMu.Unlock()
	if err := m.store.SetStatusUnlessTerminal(id, StatusActive); err != nil {
		m.log.WithError(err).WithField("id", id).
			Warn("group: reconnect: SetStatus active failed")
	}
}

// tryReconnectLegacySub reconnects the legacy s.sub subscriber, apart from peerSubs.
// It is a no-op when s.sub is nil.
func (m *Manager) tryReconnectLegacySub(ctx context.Context, sess *Session, id string) {
	if !sess.LegacySubPresent() {
		return
	}
	m.log.WithField("id", id).
		Debug("group: reconnect: attempting legacy owner-feed subscribe")
	timeoutCtx, cancel := context.WithTimeout(ctx, reconnectAttemptTimeout)
	defer cancel()
	if err := sess.ReconnectLegacySub(timeoutCtx); err != nil {
		m.log.WithError(err).WithField("id", id).
			Debug("group: reconnect: legacy owner-feed subscribe failed")
		m.reconnectRecordFailure(id, err)
		return
	}
	m.reconnectMu.Lock()
	delete(m.reconnectState, id)
	m.reconnectMu.Unlock()
	if sErr := m.store.SetStatusUnlessTerminal(id, StatusActive); sErr != nil {
		m.log.WithError(sErr).WithField("id", id).
			Warn("group: reconnect: SetStatus active failed")
	}
	m.log.WithField("id", id).
		Info("group: reconnect: legacy owner-feed subscribe restored")
}

// reconnectShouldAttempt is false during a group's backoff. It gates tryReconnect and
// tryReconnectLegacySub, not the per-peer path.
func (m *Manager) reconnectShouldAttempt(id string, now time.Time) bool {
	m.reconnectMu.Lock()
	defer m.reconnectMu.Unlock()
	st, ok := m.reconnectState[id]
	if !ok {
		return true
	}
	return !st.nextAttempt.After(now)
}

// peerReconnectShouldAttempt is the per-peer backoff check, so only the wedged peer is
// skipped.
func (m *Manager) peerReconnectShouldAttempt(id string, pk cipher.PubKey, now time.Time) bool {
	m.reconnectMu.Lock()
	defer m.reconnectMu.Unlock()
	peers, ok := m.peerReconnectState[id]
	if !ok {
		return true
	}
	st, ok := peers[pk]
	if !ok {
		return true
	}
	return !st.nextAttempt.After(now)
}

// reconnectRecordFailure counts a group failure and logs at thresholds. It sets an
// absolute nextAttempt so the loop's skip path stays cheap.
func (m *Manager) reconnectRecordFailure(id string, attemptErr error) {
	m.reconnectMu.Lock()
	st, ok := m.reconnectState[id]
	if !ok {
		st = &reconnectState{}
		m.reconnectState[id] = st
	}
	st.failures++
	transition := applyBackoffTransition(st)
	failures := st.failures
	m.reconnectMu.Unlock()
	if transition != "" {
		m.log.WithError(attemptErr).WithField("id", id).
			WithField("failures", failures).
			WithField("next_interval", transition).
			Warn("group: reconnect: extending backoff")
	} else {
		m.log.WithError(attemptErr).WithField("id", id).
			WithField("failures", failures).
			Debug("group: reconnect: attempt failed")
	}
}

// peerReconnectRecordFailure is reconnectRecordFailure for one (id, peer), so a wedged
// peer backs off alone.
func (m *Manager) peerReconnectRecordFailure(id string, pk cipher.PubKey, attemptErr error) {
	m.reconnectMu.Lock()
	peers, ok := m.peerReconnectState[id]
	if !ok {
		peers = make(map[cipher.PubKey]*reconnectState)
		m.peerReconnectState[id] = peers
	}
	st, ok := peers[pk]
	if !ok {
		st = &reconnectState{}
		peers[pk] = st
	}
	st.failures++
	transition := applyBackoffTransition(st)
	failures := st.failures
	m.reconnectMu.Unlock()
	if transition != "" {
		m.log.WithError(attemptErr).WithField("id", id).
			WithField("peer", pk.String()).
			WithField("failures", failures).
			WithField("next_interval", transition).
			Warn("group: reconnect: extending per-peer backoff")
	} else {
		m.log.WithError(attemptErr).WithField("id", id).
			WithField("peer", pk.String()).
			WithField("failures", failures).
			Debug("group: reconnect: per-peer attempt failed")
	}
}

// peerReconnectClear drops (id, peer) backoff on reconnect success or eviction.
func (m *Manager) peerReconnectClear(id string, pk cipher.PubKey) {
	m.reconnectMu.Lock()
	defer m.reconnectMu.Unlock()
	peers, ok := m.peerReconnectState[id]
	if !ok {
		return
	}
	delete(peers, pk)
	if len(peers) == 0 {
		delete(m.peerReconnectState, id)
	}
}

// applyBackoffTransition sets nextAttempt from the failure count and returns the interval
// if a threshold was crossed, else "". The caller holds reconnectMu.
func applyBackoffTransition(st *reconnectState) string {
	switch {
	case st.failures == reconnectBackoffFailures2:
		st.nextAttempt = time.Now().UTC().Add(reconnectBackoffInterval2)
		return reconnectBackoffInterval2.String()
	case st.failures == reconnectBackoffFailures1:
		st.nextAttempt = time.Now().UTC().Add(reconnectBackoffInterval1)
		return reconnectBackoffInterval1.String()
	case st.failures > reconnectBackoffFailures2:
		// Stay at the 30min cadence for any subsequent failures.
		st.nextAttempt = time.Now().UTC().Add(reconnectBackoffInterval2)
	case st.failures > reconnectBackoffFailures1:
		// Stay at the 5min cadence between the two thresholds.
		st.nextAttempt = time.Now().UTC().Add(reconnectBackoffInterval1)
	}
	return ""
}

// ReplayHistory replays recent messages of a group through the handler, for late syncs
// such as wasm joins. Consumers must dedup against live ones.
func (m *Manager) ReplayHistory(id string) { m.replaySessionHistory(id) }

// replaySessionHistory replays a session's last resumeReplayMessageCap messages through
// the handler, best-effort.
func (m *Manager) replaySessionHistory(id string) {
	m.mu.RLock()
	sess := m.sessions[id]
	m.mu.RUnlock()
	m.onMessageMu.Lock()
	handler := m.onMessage
	m.onMessageMu.Unlock()
	if sess == nil || handler == nil {
		return
	}
	sess.ReplayHistoryThrough(handler, resumeReplayMessageCap)
}

// Close stops the reconnect loop and every session, returning the first error. It does
// not close the Store, and is idempotent.
func (m *Manager) Close() error {
	m.reconnectMu.Lock()
	cancel := m.reconnectCancel
	m.reconnectCancel = nil
	m.reconnectCtx = nil
	m.reconnectMu.Unlock()
	if cancel != nil {
		cancel()
		m.reconnectWG.Wait()
	}
	m.StopProbeListener()
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = make(map[string]*Session)
	m.mu.Unlock()
	var firstErr error
	for _, s := range sessions {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Get returns the persisted record for an ID.
func (m *Manager) Get(id string) (Record, bool, error) { return m.store.Get(id) }

// MarkMessageDelivered updates LastMessageAt for a message delivered outside the handler
// chain. It is best-effort, as only the lag indicator depends on it.
func (m *Manager) MarkMessageDelivered(groupID string, ts time.Time) {
	if err := m.store.MarkMessage(groupID, ts); err != nil {
		m.log.WithError(err).WithField("id", groupID).
			Debug("group: MarkMessageDelivered: store update failed")
	}
	// Liveness flows through Session.lastInboundNs in onUpdate. LastMessageAt only seeds it
	// after a restart.
}

// SubscriberAlive is true for owners and for members whose last Connect succeeded, and
// false when pending or without a live session.
func (m *Manager) SubscriberAlive(id string) bool {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok || sess == nil {
		return false
	}
	return sess.SubscriberAlive()
}

// PeerLiveness returns last-inbound time per peer, empty without a session or for owners
// with no peer feeds. Zero means nothing seen yet.
func (m *Manager) PeerLiveness(id string) map[cipher.PubKey]time.Time {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok || sess == nil {
		return map[cipher.PubKey]time.Time{}
	}
	peers := sess.PeerPKs()
	out := make(map[cipher.PubKey]time.Time, len(peers))
	for _, pk := range peers {
		out[pk] = sess.PeerLastInbound(pk)
	}
	return out
}

// PeerUpdateCount returns OnUpdate calls per peer, shaped like PeerLiveness, to help
// find where messages are dropped.
func (m *Manager) PeerUpdateCount(id string) map[cipher.PubKey]uint64 {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok || sess == nil {
		return map[cipher.PubKey]uint64{}
	}
	return sess.PeerUpdateCounts()
}

// List returns every persisted record.
func (m *Manager) List() ([]Record, error) { return m.store.List() }

// BuildInvite encodes an invite link, for admins and members with PermAddMembers. It
// names only admins, so the join policy still applies.
func (m *Manager) BuildInvite(id string) (string, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("group: BuildInvite: no record for %s", id)
	}
	if !r.MemberMay(m.myPK, PermAddMembers) || r.Bans(m.myPK) {
		return "", errors.New("group: BuildInvite: only admins can issue invites")
	}
	issuer := m.myPK
	if !r.AdministeredBy(m.myPK) {
		issuer = cipher.PubKey{}
	}
	inv := Invite{
		ID:      r.ID,
		Name:    r.Name,
		OwnerPK: r.OwnerPK,
		Port:    r.Port,
		Mode:    r.Mode,
		// Kind, so a channel arrives as a channel. Mode cannot express it
		// — a channel and a public group share ModePublic.
		Kind: r.Kind,
		// Name other admins, self first since we are alive and watching, and first is never
		// trimmed by the cap.
		Admins: inviteAdmins(r, issuer),
		// Tell the joiner the price up front so paying it costs no extra
		// round trip. A stale link just gets challenged.
		PoWBits: r.JoinPoWRequired(),
	}
	// The key is not in the link. It is sent on approval, so a forwarded link grants nothing
	// and the key can rotate.
	return EncodeInvite(inv)
}

// inviteAdmins returns admins other than the founder, issuer first, trimmed to the
// fan-out cap so the link stays short.
func inviteAdmins(r Record, issuer cipher.PubKey) []cipher.PubKey {
	others := admissionOrder(issuer, r.OwnerPK, r.Admins)
	if len(others) > maxAdmissionTargets-1 {
		others = others[:maxAdmissionTargets-1]
	}
	return others
}

// openLocked is the shared "open and remember" helper. Caller does
// not need to hold m.mu — this method acquires it.
func (m *Manager) openLocked(r Record) (*Session, error) {
	// A second session would fight the first for the port and the feed files.
	m.mu.Lock()
	open, live := m.sessions[r.ID]
	delete(m.sessions, r.ID)
	m.mu.Unlock()
	if live {
		_ = open.Close() //nolint:errcheck
	}
	m.onMessageMu.RLock()
	h := m.onMessage
	m.onMessageMu.RUnlock()
	sess, err := Open(Config{
		MyPK:              m.myPK,
		MySK:              m.mySK,
		Record:            r,
		DmsgC:             m.dmsgC,
		DataDir:           m.dataDir,
		InMemoryDB:        m.inMemoryDB,
		Logger:            m.log,
		HeartbeatInterval: m.heartbeatInterval,
		PeerFanout:        m.peerFanout,
		MemoryMessages:    m.memoryMessages,
	})
	if err != nil {
		return nil, fmt.Errorf("group: open %s: %w", r.ID, err)
	}
	if h != nil {
		sess.SetMessageHandler(m.wrapHandler(r.ID, h))
	}
	// Persist reconciled roster changes back to the store so group info/list
	// reflect convergence and it survives restart (#3426).
	sess.SetRosterChangeHandler(m.persistRoster(r.ID))
	// Off this session's receive pump: ending the membership closes the session.
	sess.SetRemovedHandler(func() { go func() { _ = m.terminate(r.ID, StatusRemoved) }() }) //nolint:errcheck
	sess.SetModChangeHandler(m.persistModeration(r.ID))
	sess.SetMessageRemovedHandler(func(rm RemovedMessage) { m.messageRemovedNotify(r.ID, rm) })
	sess.SetInfoChangeHandler(m.persistName(r.ID))
	// Key rotations converge through the same gossip channel, and the
	// converged key MUST survive a restart — see persistKeys.
	sess.SetKeyChangeHandler(m.persistKeys(r.ID))
	// Persist the replay watermarks, or a restart reopens every replay window, so failure
	// here warrants a warning.
	sess.SetMutationSeenHandler(func(seen map[string]time.Time) {
		if err := m.store.SetMutationSeen(r.ID, seen); err != nil {
			m.log.WithError(err).WithField("id", r.ID).
				Warn("group: persisting gossip replay watermarks failed; a restart would reopen the replay window")
		}
	})
	// Install the join handler on every session. It re-checks admin authority, so a promoted
	// member can act without reopening.
	sess.SetJoinRequestHandler(m.admissionHandler(r.ID))
	sess.SetLeaveHandler(m.leaveHandler(r.ID))
	m.mu.Lock()
	m.sessions[r.ID] = sess
	m.mu.Unlock()
	// Re-broadcast the roster so late joiners get create-time members too (#3426). Delayed
	// so the publisher and dmsg settle first.
	go func() {
		time.Sleep(rosterBroadcastDelay)
		sess.BroadcastRoster()
		// Re-broadcast moderation so joiners learn standing bans and mutes. Do it after the
		// roster, so a ban's removal does not race the add.
		sess.BroadcastModeration()
	}()
	return sess, nil
}

// wrapHandler updates LastMessageAt on every message, inbound and self-echo, not just on
// sends.
func (m *Manager) wrapHandler(id string, h MessageHandler) MessageHandler {
	return func(groupID string, senderPK cipher.PubKey, msg Message) {
		_ = m.store.MarkMessage(id, msg.TS) //nolint:errcheck
		h(groupID, senderPK, msg)
	}
}

// defaultPortAlloc picks a random port in [GroupPortBase, GroupPortBase+GroupPortSpan).
// Tests override via portAlloc.
func defaultPortAlloc() (uint16, error) {
	const (
		base = uint16(60000)
		span = uint16(5000) // [60000, 65000), well clear of the pair range
	)
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	raw := uint16(b[0])<<8 | uint16(b[1])
	return base + raw%span, nil
}

// uniqueWithSelf de-duplicates extras and adds self, so a resumed owner is never locked
// out of its own allowlist.
func uniqueWithSelf(self cipher.PubKey, extras []cipher.PubKey) []cipher.PubKey {
	seen := map[cipher.PubKey]struct{}{self: {}}
	out := []cipher.PubKey{self}
	for _, pk := range extras {
		if _, dup := seen[pk]; dup {
			continue
		}
		seen[pk] = struct{}{}
		out = append(out, pk)
	}
	return out
}
