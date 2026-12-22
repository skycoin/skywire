// Package group pkg/skychat/group/manager.go c3-app-chat
// this visor's collection of group sessions, parallel to pairing.Manager.
//
// The Manager owns the bbolt Store and a map[groupID]*Session of
// live runtime state. It glues persistence to lifecycle:
//
//   - Create: owner-side; allocates port + AES key (private mode),
//     persists the record, opens the publisher.
//   - Join: member-side; takes an invite, persists the record,
//     opens the subscriber + Connect.
//   - Leave: member-side; transitions to StatusLeft and tears the
//     session down.
//   - Delete: owner-side; revokes the record, tears down.
//   - Resume: on startup, walk the store and reopen everything
//     that's still active.
//   - SendToGroup: owner-side relay path. Member-side outgoing is
//     handled by skychat's existing 1:1 wire with a group_id tag;
//     the skychat app calls this on the owner side after receiving
//     such a message.
//
// Message fan-out: a single MessageHandler is installed at Manager
// init and propagated to every Session, so skychat's hub just
// receives a (groupID, senderPK, msg) tuple and turns it into an
// SSE event.
package group

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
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

	// portAlloc decides which DMSG port to assign to a brand-new
	// owner-side group. Defaults to a random pick from a reserved
	// range; tests override it.
	portAlloc func() (uint16, error)

	onMessageMu sync.RWMutex
	onMessage   MessageHandler
	// onMessageRemoved is guarded by onMessageMu. See
	// SetMessageRemovedHandler.
	onMessageRemoved func(groupID string, rm RemovedMessage)

	// onJoinRequestNotify is fired when a new join request lands on
	// this visor's approval queue, so the app layer can raise an SSE
	// event + OS notification. See SetJoinRequestNotifier.
	onJoinRequestMu     sync.RWMutex
	onJoinRequestNotify func(JoinRequest)

	// pendingJoinLast rate-limits re-asks per group, keyed by group ID.
	// Guarded by reconnectMu, which already serializes the background
	// loop that drives the retries.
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

	// probe holds the well-known describe listeners — the port that
	// makes a short skychat:// group address resolvable. Per-visor
	// rather than per-session, because the whole point is to be
	// reachable without knowing any group's port. See probe.go.
	probe probeListener

	// profileSrc is what this visor publishes about itself, served on
	// the same describe port. Nil (the default) publishes nothing. See
	// profile.go.
	profileMu  sync.RWMutex
	profileSrc ProfileProvider

	// reconnect loop state — see runReconnectLoop.
	reconnectCtx    context.Context
	reconnectCancel context.CancelFunc
	reconnectWG     sync.WaitGroup
	reconnectMu     sync.Mutex
	reconnectState  map[string]*reconnectState // keyed by group ID
	// peerReconnectState tracks per-(group, peer) backoff for the
	// tryReconnectPeers path so one wedged peer's failures don't
	// engage a session-level backoff that locks out healthy peers'
	// reconnect attempts. Parallel to reconnectState; the session-
	// level map still backs tryReconnect (full Connect) and
	// tryReconnectLegacySub. Outer key = group ID, inner key = peer PK.
	peerReconnectState map[string]map[cipher.PubKey]*reconnectState
}

// reconnectState tracks per-group consecutive-failure backoff so a
// permanently-unreachable owner doesn't get hammered every cycle.
// See runReconnectLoop for the state machine.
type reconnectState struct {
	failures uint32
	// nextAttempt is set when a backoff transition extends the
	// per-group interval beyond the base 30s tick. The reconnect
	// loop skips groups whose nextAttempt is still in the future.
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

	// InMemoryDB runs every session's CXO tree in memory (no DataDir /
	// filesystem). Required for the browser (js/wasm) visor. When set, DataDir
	// may be empty. Forwarded to each group.Config the Manager opens.
	InMemoryDB bool

	// Profile is what this visor publishes about itself on the describe
	// port — a display name and a small avatar. Optional: a nil provider
	// answers every profile request empty, which is what a visor whose
	// operator has set nothing should say. See profile.go.
	Profile ProfileProvider

	// HeartbeatInterval, when > 0, makes every owner-role session
	// opened by this Manager emit a periodic no-op heartbeat probe.
	// Members observe these to detect a silently-stalled CXO
	// subscriber inside ~3×interval. Zero disables (default for
	// callers that don't set it; for visor production set to 30s).
	HeartbeatInterval time.Duration

	// PeerFanout caps how many non-admin peers each non-admin session on
	// this visor follows, on top of the admins. Zero takes the package
	// default; negative opts this visor out of peer backfill entirely
	// regardless of what a group's admins chose. See Config.PeerFanout.
	PeerFanout int

	// MemoryMessages is how many messages of each group feed stay in
	// memory when the store is on disk. See Config.MemoryMessages.
	MemoryMessages int

	// JoinBurst / JoinRefill / MaxPendingJoins tune the anti-flood gates:
	// how many join attempts a group absorbs back-to-back, how fast that
	// allowance returns, and how deep the approval queue may get. Zero
	// takes the package defaults. See joincost.go for what each one
	// actually protects.
	JoinBurst       int
	JoinRefill      time.Duration
	MaxPendingJoins int
}

// DefaultHeartbeatInterval is the recommended interval an owner
// session emits its heartbeat probe. 30s gives a stall-detection
// window of ~90s without measurable wire overhead on a typical
// group.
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

// persistRoster returns a roster-change callback (installed on every session)
// that writes the reconciler's converged member+admin set back to the store,
// so group info/list reflect convergence and it survives restart. Best-effort:
// a store failure is debug-logged, not propagated — the live session state has
// already converged regardless. See #3426.
func (m *Manager) persistRoster(id string) func(members, admins []cipher.PubKey) {
	return func(members, admins []cipher.PubKey) {
		if err := m.store.SetRoster(id, members, admins); err != nil {
			m.log.WithError(err).WithField("id", id).Debug("group: persistRoster: store put failed")
		}
	}
}

// CreateOption adjusts a group at create time. Variadic so the three
// existing call sites (visor RPC, wasm, CLI) keep compiling, and so a
// future create-time choice is one more option rather than another
// parameter on every caller.
type CreateOption func(*Record)

// WithPeerBackfill sets whether any online member may serve this group's
// history to a joiner, or only admins. The creator's choice at create
// time; an admin can change it later with Manager.SetPeerBackfill.
//
// Enabled is the default when the option is not passed — see
// Record.PeerBackfillDisabled for what the setting costs and protects.
func WithPeerBackfill(enabled bool) CreateOption {
	return func(r *Record) { r.PeerBackfillDisabled = !enabled }
}

// WithListed opts the new group into this visor's discovery catalog, so
// anyone holding the host's public key can find it.
//
// Off when the option is not passed, and that default is load-bearing:
// the catalog is the only thing here that turns one key into a list, so an
// entry has to be asked for. See Record.Listed.
func WithListed(listed bool) CreateOption {
	return func(r *Record) { r.Listed = listed }
}

// Create constructs a new owner-side group, persists it, and opens
// the publisher. Returns the persisted Record (with ID + Port + key
// populated) so the caller can build the invite link.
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

// Join accepts an invite link and asks the group for admission.
//
// Thin wrapper over RequestJoin, which owns the whole flow: ask, act on
// the answer, and fall back to the legacy direct-subscribe path when the
// group runs a build without admission control. Kept as a named method
// because it is the API every caller (visor RPC, wasm, CLI) already
// speaks.
//
// Pre-admission-control this method persisted a record and dialed the
// owner's publisher immediately, which only worked if an admin had
// already run AddMember for this PK out of band — the invite link alone
// never granted access. See RequestJoin for what replaced that.
func (m *Manager) Join(inv Invite) (Record, error) {
	return m.RequestJoin(inv, "")
}

// Leave (member) or Delete (owner): both tear down the session and
// move the record to a terminal status. Idempotent on a missing or
// already-terminal record.
//
// Leave also asks an admin to take this visor off the roster, in the
// background, so the others stop listing it.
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

// Delete tears down an admin-side group and marks it revoked. Only
// visors that AdministeredBy on the record may delete; non-admin members
// should call Leave instead. Returns an error for the wrong-role
// case so a typo doesn't silently revoke a group that another
// admin still owns.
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
	// Drop all per-peer reconnect state for this group — the session
	// (and its peerSubs) are gone, so any remaining (id, peer) entries
	// in peerReconnectState would be unreachable memory until next
	// process restart.
	m.reconnectMu.Lock()
	delete(m.reconnectState, id)
	delete(m.peerReconnectState, id)
	delete(m.pendingJoinLast, id)
	m.reconnectMu.Unlock()
	// The approval queue is scoped to a live group; leaving one behind
	// would resurface stale requests if the same group ID were ever
	// rejoined, and would keep a denied PK's entry authoritative past
	// the point where the group still exists to deny them.
	if err := m.store.DeleteJoinRequests(id); err != nil {
		m.log.WithError(err).WithField("id", id).
			Debug("group: terminate: clearing join requests failed")
	}
	_ = m.store.SetStatus(r.ID, status) //nolint:errcheck
	return nil
}

// SendToGroup publishes a message into the named group's CXO feed.
// Dispatches by role:
//
//   - Owner: writes directly to the publisher via Session.Send.
//   - Member: opens a dmsg stream to the owner's relay listener
//     and submits the message; the owner re-publishes into the
//     feed with sender attribution preserved.
//
// In both cases the sender's own subscriber sees the resulting
// feed leaf and renders it to the inbox, so the UX is "type, hit
// Send, see your message in history" regardless of role.
func (m *Manager) SendToGroup(ctx context.Context, id, text string) error {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("group: SendToGroup: no live session for %s", id)
	}
	// Federated send: every member — owner OR member — publishes to
	// their OWN feed. Other members observe directly via peerSubs.
	// The relay-to-owner path (sess.SubmitToOwner) is retained as a
	// fallback only when the local visor's publisher isn't healthy
	// at send time; for steady-state groups every Send is direct.
	//
	// Pre-federated v1 routed every member message through the owner
	// as a single-point-of-failure relay. The session-level
	// infrastructure (per-member publishers, per-peer subscribers) was
	// already in place before this change — the only behavioral
	// difference is the manager's role dispatch here.
	if err := sess.Send(text); err != nil {
		// Fallback for the case where this visor's publisher isn't
		// healthy enough to publish (e.g. CXO node mid-bootstrap).
		// Only meaningful for member-role sessions — owner role has
		// nowhere to fall back to.
		// A moderation refusal is final: the relay would only be refused
		// again, or worse, report success for a message nobody shows.
		if sess.cfg.Record.Role == RoleMember && !errors.Is(err, ErrPostNotPermitted) {
			if relayErr := sess.SubmitToOwner(ctx, text); relayErr == nil {
				m.kickReconnect(ctx, id)
				_ = m.store.MarkMessage(id, time.Now().UTC()) //nolint:errcheck
				return nil
			}
		}
		return err
	}
	_ = ctx //nolint:staticcheck // ctx kept in signature for the relay-fallback branch

	_ = m.store.MarkMessage(id, time.Now().UTC()) //nolint:errcheck
	return nil
}

// Unsend removes a message the local visor published to group id,
// identified by its UnixNano timestamp. Only the sender can unsend their
// own message (a publisher controls only its own feed); the deletion
// propagates to subscribers via CXO snapshot-diff replication. Returns an
// error if there is no live session for the group.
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
	// Post-#admin-roles: roster authority lives on the Admins set, not
	// on Role. Role still distinguishes publisher (owner) from
	// subscriber (member) infrastructure at session-open time, but
	// "who can add members" is now any visor whose PK is in
	// r.AdministeredBy(). The founder check inside AdministeredBy keeps the legacy
	// owner-only behavior on records whose Admins slice is empty.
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
	r.Members = append(r.Members, pk)
	if err := m.store.Put(r); err != nil {
		return Record{}, fmt.Errorf("group: AddMember: store: %w", err)
	}
	if live {
		// AddMember is additive so evicted is typically empty here,
		// but route the result through peerReconnectClear anyway so
		// the cleanup invariant holds uniformly for every code path
		// that calls SetAllowlist — a future RemoveMember (or any
		// caller that shrinks the allowlist) gets the per-peer
		// backoff state dropped automatically.
		evicted, _ := sess.SetAllowlist(r.Members) //nolint:errcheck
		for _, pk := range evicted {
			m.peerReconnectClear(id, pk)
		}
		// Federated gossip emit (step 2 of #2636 RFC): publish a
		// signed RosterMutation onto THIS visor's publisher feed so
		// other visors' subscribers learn of the roster change
		// without an explicit invite re-issuance. Best-effort — a
		// failure here doesn't roll back the local store change;
		// the operator can re-trigger emission by re-calling
		// AddMember (idempotent) once the publisher is healthy.
		if _, err := sess.PublishRosterMutation(RosterOpAdd, pk, 0); err != nil {
			m.log.WithError(err).WithField("id", id).WithField("peer", pk.String()).
				Debug("group: AddMember: gossip emit failed; local state still consistent")
		}
	}
	return r, nil
}

// PromoteAdmin adds pk to the group's Admins set. Callable by any
// existing admin. Idempotent — promoting an already-admin returns the
// current record without mutating storage. The promoted PK gains
// roster authority (AddMember / BuildInvite / Delete / promote+demote)
// from the moment this call returns successfully on this visor; other
// visors learn of the change through the next out-of-band roster
// gossip (admin-mirror PR adds the on-feed channel).
//
// Note: in the federated send architecture, the promoted PK does not
// need to already be a Member — promotion is a roster-authority grant,
// not a membership change. Practically, an admin who isn't also a
// member is unusual; callers should treat that as a separate AddMember
// step where they want it.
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
	r.Admins = append(r.Admins, pk)
	r.EnsureFounderInAdmins()
	if err := m.store.Put(r); err != nil {
		return Record{}, fmt.Errorf("group: PromoteAdmin: store: %w", err)
	}
	// Federated gossip emit (step 2 of #2636 RFC). See AddMember
	// for rationale. Member-side roster derivation needs to know
	// the promoted PK is an admin so its mutations are accepted by
	// the reconciler downstream.
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if live {
		// Admin-aggregator topology hook (#2685 admin-aggregator
		// design): the live session's peerSubs depend on the admin
		// set. A promote means a non-admin member that previously
		// skipped this peer must now subscribe; an admin member's
		// set is unchanged but the call is cheap and idempotent.
		// SetAdminRoster is best-effort — errors are logged at
		// Debug, the next call will reconcile.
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

// DemoteAdmin removes pk from the group's Admins set. Refuses to
// demote the founder (r.OwnerPK) — the founder is the immutable
// recovery anchor and demoting them would lock the group out of
// roster recovery if every other admin's visor went offline. Other
// admins MAY demote each other (no protection beyond the founder
// rule); the assumption is that admins trust each other by virtue of
// having been promoted.
//
// Idempotent on a PK that wasn't an admin to begin with — returns the
// current record without mutating storage. Errors only on store
// failure, the founder-demote attempt, and the only-admins-can-demote
// gate.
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
	out := r.Admins[:0]
	mutated := false
	for _, a := range r.Admins {
		if a == pk {
			mutated = true
			continue
		}
		out = append(out, a)
	}
	if !mutated {
		return r, nil // nothing to do — pk wasn't in the explicit Admins slice
	}
	r.Admins = out
	r.EnsureFounderInAdmins()
	if err := m.store.Put(r); err != nil {
		return Record{}, fmt.Errorf("group: DemoteAdmin: store: %w", err)
	}
	// Federated gossip emit (step 2 of #2636 RFC). See PromoteAdmin.
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if live {
		// Admin-aggregator topology hook (#2685 admin-aggregator
		// design): a demote means non-admin members must drop the
		// peerSub to the demoted PK (their leaves no longer reach
		// non-admins directly — only via the still-admins' republish).
		// See SetAdminRoster docstring.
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

// resumeReplayMessageCap is the max number of historical messages
// per group replayed into the in-memory inbox on Resume. Capped so
// a long-lived group with thousands of messages doesn't blow the
// inbox-ring-buffer or the SSE fan-out queues on startup. 100 is
// enough to give a freshly-restarted operator immediate context
// without forcing them to scrape the persistent CXO tree directly.
const resumeReplayMessageCap = 100

// Resume walks the store and reopens every non-terminal session.
// Terminal records (left / revoked / denied / banned) are skipped; the
// operator can `group join <invite>` again to bring them back.
//
// Awaiting-approval records are skipped too, but for the opposite
// reason: they are not finished, they have not started. Without an
// allowlist seat a subscribe would just be refused, so the reconnect
// loop's retryPendingJoins re-asks instead and opens the session the
// moment an admin approves.
//
// On reopen, the most recent resumeReplayMessageCap messages per
// group are replayed through the registered handler so consumers
// (visor inbox → group listen) see immediate context after a visor
// restart, rather than an empty feed until the next live message
// arrives. The replay drives the same handler path as live messages,
// so order and shape match what a steady-state listener would see.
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
			// Resume runs at visor startup — same bounded budget as
			// the background reconnect tick so one unreachable
			// owner can't stall the whole Resume loop.
			resumeCtx, cancel := context.WithTimeout(context.Background(), reconnectAttemptTimeout)
			err := sess.Connect(resumeCtx)
			cancel()
			if err != nil {
				m.log.WithError(err).WithField("id", r.ID).
					Warn("group: Resume: member subscribe connect (will retry in background)")
				// Mark pending; runReconnectLoop will re-attempt on
				// its 30s cadence (with backoff on repeated failures)
				// until the owner becomes reachable.
				_ = m.store.SetStatusUnlessTerminal(r.ID, StatusPending) //nolint:errcheck
			}
		}
		m.replaySessionHistory(r.ID)
	}
	m.startReconnectLoop()
	// The describe port is bound unconditionally, not only when this
	// visor already hosts something: a group can be created at any point
	// after startup, and a listener that only appeared for visors that
	// happened to hold a group at boot would leave every freshly created
	// group's short address dead until the next restart.
	m.StartProbeListener()
	return nil
}

// reconnectInterval is the base cadence the reconnect loop walks
// pending sessions on. Short enough that a peer's chat-app restart
// (which usually completes inside 30s) auto-heals without operator
// intervention; long enough that a permanently-unreachable owner
// isn't dial-hammered.
const reconnectInterval = 30 * time.Second

// reconnectWarmupInterval is the fast cadence the reconnect loop uses while a
// session still has a peer that has NEVER connected (its initial peer-sub dial
// failed because the peer wasn't listening yet — the common case when two
// members start close together, or a member joins late). At the steady
// reconnectInterval (30s) that peer's first message took ~30-40s to arrive
// (measured, 2026-07-02). While any peer is still "warming" (never connected and
// under its failure budget) the loop ticks at this cadence so a late joiner
// converges in a few seconds; it eases back to reconnectInterval once every peer
// is attached, so steady-state groups keep their low-churn 30s cadence. A
// genuinely dead peer stops qualifying once it exhausts reconnectBackoffFailures1
// attempts, so one dead peer can't pin the loop fast forever.
const reconnectWarmupInterval = 3 * time.Second

// subscriberStaleThreshold is the lag (now - Session.LastInbound())
// above which a member session is considered stale enough to warrant
// a reconnect attempt. Set to 3× the owner heartbeat cadence (~30s)
// plus jitter, so a single missed heartbeat doesn't trigger flap but
// two consecutive misses do. Used both by
// Session.SubscriberAlive (the operator-visible /status flag) and
// Manager.detectStaleAndReconnect (the background recovery driver).
//
// Post-#unified-liveness: there is now ONE liveness signal
// (Session.lastInboundNs, bumped on every onUpdate event including
// heartbeats), so the previous heartbeat-vs-chat-traffic threshold
// split is gone — heartbeats are bumps of lastInbound just like
// chat messages, and the single threshold applies to both.
const subscriberStaleThreshold = 100 * time.Second

// reconnectAttemptTimeout bounds each per-peer Connect call so the
// reconnect loop can't get stuck on a single slow group while other
// pending groups starve. Post-#2608 the deadline is threaded as a
// context all the way to ps.Connect, so the bound is enforced cleanly
// rather than as a goroutine outer-wait that orphaned its inner work.
//
// Sized for the cold-start case: each per-peer attempt must complete
// dmsg-dial + noise XK handshake + initial subscribe-state exchange
// within this budget. On a freshly-restarted visor with no warmed-up
// dmsg session to the peer's delegated server, the dial alone can
// take ~1-2s; the noise handshake adds another 0.5-1.5s; the
// subscribe-state exchange another 0.5-1s. 5s — the pre-bump value —
// was just-enough on a healthy network and routinely deadline-
// exceeded after a router-reset or a fresh-cold-restart, putting the
// session into the 10-fail backoff schedule for no real reason. 15s
// is comfortable headroom while still small enough that per-peer
// stalls don't dominate the reconnect loop's wall time across a
// group of N=10 members (worst case N*15s = 150s, still inside
// subscriberStaleThreshold's reconnect cadence).
const reconnectAttemptTimeout = 15 * time.Second

// Backoff transition thresholds. After this many consecutive
// failures on a given group, the per-group nextAttempt is bumped
// out so the loop skips it until enough wall time has passed.
const (
	reconnectBackoffFailures1 = 10
	reconnectBackoffInterval1 = 5 * time.Minute
	reconnectBackoffFailures2 = 30
	reconnectBackoffInterval2 = 30 * time.Minute
)

// startReconnectLoop launches the background goroutine that retries
// failed member-side Connects. Safe to call multiple times — the
// second call is a no-op while the loop is already running.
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

// runReconnectLoop is the background recovery driver. On a 30s
// cadence it walks every member-role session and triggers a
// reconnect on any whose Session.LastInbound() is stale (or never
// recorded). Status is no longer manipulated by this loop — Status
// is configuration state (Active/Pending/Revoked) set by the
// operator's join/leave actions and by Connect-result transitions.
// Health is computed live from LastInbound by SubscriberAlive.
//
// Logging levels follow the spec:
//   - debug: every reconnect attempt (success or failure)
//   - info:  every successful reconnect
//   - warn:  every backoff-interval transition
func (m *Manager) runReconnectLoop(ctx context.Context) {
	defer m.reconnectWG.Done()
	// Adaptive cadence: fast (reconnectWarmupInterval) while any peer is still
	// warming up, easing back to reconnectInterval once every peer is attached.
	// This is the recovery side of the "late joiner takes ~30-40s to receive its
	// first message" fix — the initial peer-sub Connect can fail (peer not
	// listening yet) and this loop is what retries it; at 30s that retry was slow.
	// A single timer (not a fixed Ticker) so the interval can change per pass.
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
		// Re-ask any group holding us in its approval queue. Rides this
		// loop rather than owning a timer because it is the same job —
		// keep trying in the background until the group lets us in — and
		// pendingJoinShouldAttempt rate-limits it independently of this
		// loop's adaptive cadence.
		m.retryPendingJoins(ctx)
		// Re-key any group whose current key has aged or volumed out.
		// Rides this loop for the same reason: the thresholds are hours
		// to days, so being evaluated on a 30s-to-5s adaptive tick is
		// enormously more often than needed and costs one store List.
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

// hasWarmingPeer reports whether any active/pending session still has a peer that
// has never connected (zero PeerLastInbound) and is still within its fast-retry
// budget (fewer than reconnectBackoffFailures1 failures). The reconnect loop uses
// this to hold the fast warmup cadence while a freshly-joined or late-arriving
// peer converges, then ease back to the steady 30s once everyone is attached. A
// dead peer stops qualifying once it exhausts its budget (it then falls to the
// 5min/30min backoff), so one dead peer can't keep the loop fast forever.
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

// detectStaleAndReconnect walks every session (both owner-role AND
// member-role) and triggers a reconnect attempt on any whose
// Session.LastInbound() is older than subscriberStaleThreshold (or
// whose session has never observed an inbound, indicated by a zero
// LastInbound).
//
// This is the recovery driver for the unified liveness signal:
// SubscriberAlive is a pure function of LastInbound, and this
// pass is what wakes a stuck subscriber back up. Unlike the
// pre-#unified-liveness version, this does NOT touch
// Record.Status — Status now reflects configuration state only
// (joined/left/revoked), not subscriber health. Health is
// computed live from LastInbound on every /status read.
//
// Pre-#2580 only member-role sessions had subscribers needing
// reconnect (owner just published, didn't subscribe). Post-#2580
// (federated send) every session — owner included — has a
// peerSubs map of per-PK subscribers to other members' feeds, and
// those need the same auto-reconnect coverage. Without it, when a
// peer restarts its publisher (e.g. operator does group leave +
// rejoin to refresh a stale subscriber), the owner's peerSub to
// that peer goes stale and never recovers until the owner halts
// its own visor.
//
// Skips: revoked records, sessions without a corresponding live
// Session in m.sessions. A zero LastInbound on a live session IS
// treated as stale — we never saw any peer leaf arrive, so a
// reconnect is warranted.
//
// Granularity: staleness is checked PER-PEER. Session.PeerPKs() is
// the canonical list of peerSubs; for each, Session.PeerLastInbound()
// returns the per-peer liveness signal. Any peer whose individual
// peerSub is stale triggers a reconnect attempt, independent of how
// active the other peers are. This closes the gap where one chatty
// peer's bumps to the session-wide LastInbound() masked a silent
// peer's failed peerSub from the reconnect machinery.
//
// Reconnect path: per-stale-peer, ReconnectPeer(pk) runs one peerSub
// Connect under reconnectAttemptTimeout. The session-level
// reconnectShouldAttempt backoff still gates the whole session (we
// don't churn on a wedged group), so a peer that fails repeatedly
// inherits the session's backoff schedule rather than getting its
// own. Per-peer backoff would be a follow-up refinement if we see
// e.g. one bad peer perpetually triggering retries.
//
// Fallback: if a session has no peerSubs (legacy owner-only members
// where federated send hasn't kicked in, or owner sessions on
// pre-federated binaries), fall back to the session-wide
// LastInbound + Session.Connect path so those visors keep the
// reconnect coverage they had pre-this-change.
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
		// Both Active and Pending records get the stale-check.
		// Active records that drift stale + Pending records that
		// never finished the initial Connect both want a kick from
		// the same reconnect machinery. Terminal states (Left,
		// Revoked) are skipped — the operator's intent is "not in
		// the group anymore", not "in the group but unhealthy".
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
			// Fallback to session-wide signal when this session
			// doesn't have peerSubs (legacy code paths). Same
			// semantics as before this change.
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
		// Per-peer staleness check. Collect the stale peers under
		// one read of the clock so the iteration sees a consistent
		// "now". One reconnect attempt per stale peer per tick.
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
		// Legacy s.sub staleness check — separate field, separate
		// liveness signal. Member sessions where openMember attached
		// the legacy owner-feed subscriber can have every peerSub
		// alive (so the per-peer loop above produces an empty
		// stalePeers list) while s.sub is silently wedged. The
		// per-peerSub liveness map from #2606 doesn't cover s.sub
		// because it lives outside peerSubs (deferred D4 cleanup),
		// so without this branch a wedged s.sub stays dead until the
		// operator does leave + rejoin.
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
		// Per-peer path: tryReconnectPeers consults peerReconnectShouldAttempt
		// internally for each peer individually, so the per-peer
		// branch deliberately bypasses the session-level
		// reconnectShouldAttempt gate. Pre-T2b that gate sat HERE
		// and a single wedged peer's session-level backoff would
		// suppress every peer's reconnect attempts for the entire
		// 5min/30min window.
		if len(stalePeers) > 0 {
			m.log.WithField("id", r.ID).
				WithField("stale_peers", len(stalePeers)).
				WithField("total_peers", len(peers)).
				WithField("status", string(r.Status)).
				Debug("group: per-peer stale; kicking per-peer reconnects")
			m.tryReconnectPeers(ctx, sess, r.ID, stalePeers)
		}
		// Legacy s.sub path: still gated by the session-level
		// reconnectShouldAttempt, since s.sub failures feed into
		// reconnectRecordFailure(id, ...) which is the session-level
		// backoff. Per-peer state lives in a separate map.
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

// tryReconnect runs one Connect attempt under reconnectAttemptTimeout.
// On success: clears per-group failure state and promotes Status →
// StatusActive (handles the join-Pending → join-Active transition;
// idempotent on records that were already Active). On failure: bumps
// the counter and applies any configured backoff transition.
// Health-reflection from this success now flows automatically:
// Session.Connect bumps lastInboundNs, so SubscriberAlive becomes
// true on the very next /status read.
func (m *Manager) tryReconnect(ctx context.Context, sess *Session, id string) {
	m.log.WithField("id", id).Debug("group: reconnect: attempting subscribe")
	// reconnectAttemptTimeout is the per-attempt deadline. Now
	// threaded as a context all the way through Session.Connect →
	// per-peer ps.Connect-via-goroutine, so a timeout returns the
	// caller cleanly instead of orphaning a goroutine and leaving a
	// per-peer Subscriber.Connect blocked indefinitely.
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

// tryReconnectPeers runs one ReconnectPeer attempt per stale peer
// in sequence. Each attempt is bounded by reconnectAttemptTimeout so
// a single wedged peer can't block the others. Treats per-peer
// success and failure independently: clears session-wide failure
// state only when at least one peer reconnected successfully,
// because that's positive evidence the session as a whole is
// recovering; records a failure otherwise so the per-group backoff
// schedule engages and we don't churn on a wedged group.
//
// Why sequential rather than parallel: each peer Connect can pull a
// CXO node mutex (#2599 fixed the publisher-side mutex; the
// subscriber side still serializes per node), and parallel attempts
// would just queue up behind each other anyway. Sequential keeps
// the log output readable and the worst-case wall time at
// N × reconnectAttemptTimeout, which is acceptable for typical
// group sizes (≤ 10 members).
func (m *Manager) tryReconnectPeers(ctx context.Context, sess *Session, id string, peers []cipher.PubKey) {
	now := time.Now().UTC()
	successes := 0
	skipped := 0
	for _, pk := range peers {
		if ctx.Err() != nil {
			return
		}
		// Per-peer backoff gate: a single wedged peer in 5min/30min
		// backoff doesn't lock out the other stale peers' attempts.
		// Pre-T2b this gate lived at the session level above the
		// whole tryReconnectPeers call, so any one peer accumulating
		// reconnectBackoffFailures1 failures suppressed reconnects
		// for every peer in the session for the entire backoff
		// window. Per-peer state fixes that.
		if !m.peerReconnectShouldAttempt(id, pk, now) {
			skipped++
			m.log.WithField("id", id).WithField("peer", pk.String()).
				Debug("group: reconnect: peer in backoff window, skipping this tick")
			continue
		}
		m.log.WithField("id", id).WithField("peer", pk.String()).
			Debug("group: reconnect: attempting peer subscribe")
		// Per-peer deadline threaded as a context — Session.ReconnectPeer
		// honors it via the same goroutine+select pattern as
		// Session.Connect. Cancelable, no orphan goroutine pile-up.
		timeoutCtx, cancel := context.WithTimeout(ctx, reconnectAttemptTimeout)
		err := sess.ReconnectPeer(timeoutCtx, pk)
		cancel()
		if err == nil {
			successes++
			m.peerReconnectClear(id, pk)
			m.log.WithField("id", id).WithField("peer", pk.String()).
				Info("group: reconnect: peer subscribe restored")
			continue
		}
		m.peerReconnectRecordFailure(id, pk, err)
	}
	// Session-level state still tracks "at least one peer reconnect
	// succeeded this tick" so the SetStatus(Active) promotion fires
	// when the session as a whole is recovering. We clear the
	// session-level reconnectState entry on any success to keep
	// parity with the legacy session-level backoff path used by
	// tryReconnect (full Connect) — that entry continues to gate
	// THAT path even if all per-peer attempts are skipped.
	if successes > 0 {
		m.reconnectMu.Lock()
		delete(m.reconnectState, id)
		m.reconnectMu.Unlock()
		if sErr := m.store.SetStatusUnlessTerminal(id, StatusActive); sErr != nil {
			m.log.WithError(sErr).WithField("id", id).
				Warn("group: reconnect: SetStatus active failed")
		}
	}
	// No session-level reconnectRecordFailure on the per-peer path:
	// per-peer failures are recorded against their own entries
	// inside the loop. The session-level backoff schedule is reserved
	// for tryReconnect (full Connect failure) and tryReconnectLegacySub.
	_ = skipped // tracked in log lines, no further bookkeeping
}

// tryReconnectLegacySub runs one ReconnectLegacySub attempt for the
// session's legacy s.sub owner-feed subscriber. Counterpart to
// tryReconnectPeers but for the single legacy subscriber that lives
// outside the peerSubs map (deferred D4 cleanup). No-op on owner
// sessions and on member sessions where s.sub is nil.
//
// On success: clears per-group failure state and promotes Status →
// StatusActive (same shape as tryReconnect / tryReconnectPeers).
// Session.ReconnectLegacySub bumps subLastInboundNs internally so the
// next detectStaleAndReconnect tick correctly sees the session as
// fresh. On failure: records via reconnectRecordFailure so the
// per-group backoff engages.
//
// Deliberately separate from tryReconnectPeers — they target
// different subscribers (s.sub vs. peerSubs[ownerPK]) which can
// independently go stale, and routing through a single helper would
// blur which one a given log line refers to.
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

// reconnectShouldAttempt returns false when the per-group nextAttempt
// is still in the future (i.e. we're in a backoff window). True when
// there's no state (first attempt) or when the backoff has elapsed.
//
// Gates tryReconnect (full Session.Connect) and tryReconnectLegacySub;
// the per-peer path (tryReconnectPeers) uses peerReconnectShouldAttempt
// instead so a wedged session-wide backoff doesn't lock out healthy
// peers' independent reconnect attempts.
func (m *Manager) reconnectShouldAttempt(id string, now time.Time) bool {
	m.reconnectMu.Lock()
	defer m.reconnectMu.Unlock()
	st, ok := m.reconnectState[id]
	if !ok {
		return true
	}
	return !st.nextAttempt.After(now)
}

// peerReconnectShouldAttempt is the per-peer counterpart to
// reconnectShouldAttempt. Returns true when (id, peer) has no
// recorded failures or when the per-peer backoff window has elapsed.
// Lets tryReconnectPeers skip just the wedged peer rather than the
// whole session, so a single permanently-unreachable peer cannot
// engage a session-level backoff that locks out healthy peers'
// reconnect attempts.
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

// reconnectRecordFailure increments the per-group counter and emits
// a warn-level transition log when crossing one of the configured
// failure thresholds. The backoff intervals are absolute next-attempt
// times so the reconnect loop's cheap RLock-and-skip path doesn't
// have to do any arithmetic per tick.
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

// peerReconnectRecordFailure is the per-peer counterpart to
// reconnectRecordFailure. Increments the (id, peer) counter and
// applies the same backoff threshold transitions independently of
// any other peer's failure history. Lets one wedged peer accumulate
// its own backoff schedule (5min, 30min) without dragging the rest
// of the session into the same schedule.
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

// peerReconnectClear drops the per-peer backoff state for (id, peer).
// Called on per-peer reconnect success and on peer eviction
// (SetAllowlist removing a member) so the entry doesn't outlive its
// peerSub.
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

// applyBackoffTransition extends st.nextAttempt according to the same
// failure-count thresholds reconnectRecordFailure and
// peerReconnectRecordFailure both use. Caller holds reconnectMu.
// Returns the human-readable transition interval if a threshold was
// crossed in this call, or "" otherwise. Extracted so the per-group
// and per-peer paths share one backoff schedule.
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

// kickReconnect is the opportunistic-retry hook: when a member-side
// SendToGroup succeeds via the relay listener, that proves the owner
// is reachable — so it's likely a good moment to retry the failed
// subscriber Connect too. Called outside of any session lock to avoid
// contending with the regular reconnect tick.
//
// Distinct from runReconnectLoop's 30s cadence: this fires
// immediately on a successful send, often before the next tick would,
// shortening the typical recovery from <30s to <1s when the failure
// was a transient transport hiccup.
func (m *Manager) kickReconnect(ctx context.Context, id string) {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok || sess == nil || sess.sub == nil {
		return
	}
	if sess.SubscriberAlive() {
		return
	}
	// Best-effort: don't block the SendToGroup caller. The retry
	// runs in its own goroutine and surfaces results through the
	// usual reconnect logs.
	go m.tryReconnect(ctx, sess, id)
}

// ReplayHistory pumps the last resumeReplayMessageCap messages of one
// resumed group back through the registered message handler, on demand.
// Resume() already does this once per group at startup; this exported
// entry point lets a consumer re-pull after a subscribe has had time to
// sync peer CXO feeds — the wasm visor uses it to backfill group history
// into its in-memory buffer after a Join (its store doesn't survive a tab
// reload, so there is nothing to Resume; the history arrives over the
// network and this walks it into view). Safe to call repeatedly: the
// walk dedups within a call, and consumers are expected to dedup replayed
// vs. live messages on their side (the visor inbox and the wasm buffer
// both do). No-op for an unknown/closed session.
func (m *Manager) ReplayHistory(id string) { m.replaySessionHistory(id) }

// replaySessionHistory pumps the last resumeReplayMessageCap messages
// from a session's persistent tree through the registered handler.
// Best-effort: errors decoding individual leaves or running the
// handler are swallowed (debug-logged); a partial replay is better
// than no replay.
//
// D1 source set: every Session walks its local publisher (own
// sends + heartbeats), the legacy owner-feed subscriber (member
// sessions only), and every per-PK peer subscriber. The combined
// leaves are decoded, sorted by Message.TS, and tail-capped to
// resumeReplayMessageCap by Session.ReplayHistoryThrough.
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

// Close tears down every live session and returns the first error.
// Does NOT close the Store — caller still owns that.
//
// Also stops the background reconnect loop (if it was started via
// Resume). Idempotent: a second Close is a no-op.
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

// MarkMessageDelivered records that a message with the given timestamp
// reached the inbox for the named group. Belt-and-suspenders to keep
// LastMessageAt fresh independent of the wrapped-handler chain in
// openLocked: any subsystem with a Manager reference can call this
// after delivering a message externally (e.g. the visor's groupInbox
// when it drains a SSE push) so the persisted last_message_at stays
// consistent with what's actually flowing into the inbox.
//
// Idempotent and best-effort: errors are swallowed at debug level
// because a failure here is purely cosmetic — the message still
// reached its consumer; only the operator-visible lag indicator is
// affected.
func (m *Manager) MarkMessageDelivered(groupID string, ts time.Time) {
	if err := m.store.MarkMessage(groupID, ts); err != nil {
		m.log.WithError(err).WithField("id", groupID).
			Debug("group: MarkMessageDelivered: store update failed")
	}
	// Post-#unified-liveness: in-memory liveness now flows through
	// Session.lastInboundNs (set in Session.onUpdate on every event
	// batch). MarkMessageDelivered no longer touches a separate
	// flag; the message arrived via onUpdate before the inbox got
	// it, so lastInboundNs is already fresh by the time we land here.
	// The only side effect of this method now is the LastMessageAt
	// store-write above — the persisted projection of the in-memory
	// signal, used to seed lastInboundNs after a visor restart.
}

// SubscriberAlive reports the live subscriber health for the group
// id, surfaced by the chat-app's /status endpoint as the per-group
// `subscriber_alive` field. Returns true for owner-role sessions
// (no subscriber) and for member-role sessions whose most recent
// Connect() succeeded. Returns false for member-role sessions sitting
// at StatusPending or when no live session exists for the id (e.g.
// the record was left/revoked).
func (m *Manager) SubscriberAlive(id string) bool {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok || sess == nil {
		return false
	}
	return sess.SubscriberAlive()
}

// PeerLiveness returns the per-peer last-inbound timestamps for the
// given group, keyed by peer PK. Empty map if no live session, or for
// owner-role sessions that don't follow peer feeds. Zero time for a
// peer indicates the peerSub has never observed an inbound (either
// peerSub is connecting, the peer is silent, or — until #2620 — the
// legacy s.sub subscriber hasn't covered this peer's traffic).
//
// Used by Visor.GroupGet/GroupList to surface per-peer telemetry so
// operators can identify a single silent peer in an otherwise healthy
// group, rather than chasing the session-level SubscriberAlive=true
// while one member's messages quietly never arrive.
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

// PeerUpdateCount returns the per-peer count of OnUpdate-callback
// invocations observed by Session.makePeerOnUpdate for the given
// group. Parallel to PeerLiveness — same shape, same lifetime,
// same nil-on-no-session graceful degradation. Empty map for
// owner-role sessions that don't follow peer feeds.
//
// Used by Visor.GroupGet / GroupList to surface the count alongside
// PeerLastInbound so operators can localize drops across the
// receive cascade.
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

// BuildInvite encodes an invite link for an admin-side group. Any
// visor that AdministeredBy on the record can issue invites — the founder
// implicitly, and explicit Admins entries (set via PromoteAdmin).
// Members may too when the group grants PermAddMembers. Their link names
// only admins, so admission still follows the group's join policy.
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
		// Name the group's other admins so the founder isn't the only
		// door in. Self first: whoever is minting this link is
		// demonstrably alive and is the admin most likely to be watching
		// for the request, and being first also means we're never the
		// name that falls off the end of the cap.
		Admins: inviteAdmins(r, issuer),
		// Tell the joiner the price up front so paying it costs no extra
		// round trip. A stale link just gets challenged.
		PoWBits: r.JoinPoWRequired(),
	}
	// The group key is deliberately NOT in the link. It is delivered in
	// the approval response, over the encrypted relay stream, only to a
	// PK an admin has admitted — so forwarding this link grants nothing
	// on its own, a declined requester walks away with nothing, and the
	// key stays rotatable because no copy of it is loose in circulation.
	return EncodeInvite(inv)
}

// inviteAdmins picks the Invite.Admins list for a link issued by issuer:
// the group's admins other than the founder (who travels as OwnerPK and
// is always tried first), issuer at the head.
//
// Trimmed to the fan-out cap here rather than at the joiner so the link
// itself stays short enough to paste into a chat message — each PK is 66
// characters of hex before base64.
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
	// Persist the replay guard's watermarks. Unlike the roster and
	// moderation handlers this is NOT best-effort decoration: if the
	// watermarks don't survive a restart, every target's replay window
	// reopens, so a failure here is worth a warning rather than a debug
	// line.
	sess.SetMutationSeenHandler(func(seen map[string]time.Time) {
		if err := m.store.SetMutationSeen(r.ID, seen); err != nil {
			m.log.WithError(err).WithField("id", r.ID).
				Warn("group: persisting gossip replay watermarks failed; a restart would reopen the replay window")
		}
	})
	// Admission: the session authenticates inbound join requests against
	// the transport and hands them here for the policy decision. Installed
	// on every session, not just owner-role ones — the handler re-checks
	// admin authority against the live record, and installing it uniformly
	// means a member promoted to admin can act without reopening.
	sess.SetJoinRequestHandler(m.admissionHandler(r.ID))
	sess.SetLeaveHandler(m.leaveHandler(r.ID))
	m.mu.Lock()
	m.sessions[r.ID] = sess
	m.mu.Unlock()
	// Re-broadcast the roster as signed gossip so late joiners can hydrate the
	// full member set — including create-time (--member) members that otherwise
	// leave no roster/ leaf to learn from (#3426 follow-up). No-ops for non-admin
	// / publisher-less sessions; idempotent on the receive side. Deferred a few
	// seconds so the publisher + dmsg have settled before we Put.
	go func() {
		time.Sleep(rosterBroadcastDelay)
		sess.BroadcastRoster()
		// Moderation converges the same way and for the same reason: a
		// joiner admitted into a group with standing bans or mutes must
		// learn them, and the response payload only covers the joiner's
		// first moment. Broadcast after the roster so a ban's implied
		// roster removal doesn't race the roster add that precedes it.
		sess.BroadcastModeration()
	}()
	return sess, nil
}

// wrapHandler decorates the user handler so every observed message
// (inbound from the feed AND owner self-echo of own sends) updates
// the record's LastMessageAt. Without this, last_message_at only
// reflected outbound SendToGroup calls — member-side records showed
// "0001-01-01" forever even with healthy inbound, and group list's
// LAST_MESSAGE column was a misleading sender-only counter.
func (m *Manager) wrapHandler(id string, h MessageHandler) MessageHandler {
	return func(groupID string, senderPK cipher.PubKey, msg Message) {
		_ = m.store.MarkMessage(id, msg.TS) //nolint:errcheck
		h(groupID, senderPK, msg)
	}
}

// defaultPortAlloc picks a random DMSG port in the range
// [GroupPortBase, GroupPortBase+GroupPortSpan). Mirrors pairing's
// deterministic allocator in spirit but uses randomness because a
// group has no canonical "(a, b)" pair to hash from — only one
// owner, and the same owner might run many groups. Tests override
// via portAlloc.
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

// uniqueWithSelf de-duplicates `extras` and ensures self is included.
// Owner-side semantics: the owner is always in their own allowlist
// so resuming after an unclean shutdown doesn't accidentally lock
// the owner out (`SetAllowlist([]pk{member1, member2})` minus self).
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
