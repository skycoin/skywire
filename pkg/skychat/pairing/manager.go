// Package pairing pkg/skychat/pairing/manager.go c3-app-chat
// a visor's collection of chat pairs.
//
// The Manager owns the bbolt Store and a map[cipher.PubKey]*Pair of
// live runtime state. It glues persistence to lifecycle: Add records
// a pair and brings up its Pair, Resume walks the store on startup
// and reopens every active pair, Remove transitions a record to
// revoked and tears down its Pair.
//
// The pairing handshake itself (sending invite messages over legacy
// skychat, awaiting ack, transitioning pending→active) is intentionally
// out of scope — it lives one layer up in PR-3, where it can drive
// the Manager via its public surface.
package pairing

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// Manager owns the persistent record set and live Pair instances.
// Safe for concurrent use.
type Manager struct {
	store      *Store
	dmsgC      *dmsg.Client
	myPK       cipher.PubKey
	mySK       cipher.SecKey
	dataDir    string
	inMemoryDB bool
	log        *logging.Logger

	// onMessage is the user-supplied callback for inbound messages.
	// Set via SetMessageHandler; applied to every Pair created or
	// resumed by the manager.
	onMessageMu sync.RWMutex
	onMessage   MessageHandler

	mu    sync.RWMutex
	pairs map[cipher.PubKey]*Pair
}

// ManagerConfig wires a Manager.
type ManagerConfig struct {
	// Store is required. The manager does not take ownership — call
	// Store.Close yourself when shutting down.
	Store *Store

	// DmsgC is the shared DMSG client passed to every Pair.
	DmsgC *dmsg.Client

	// MyPK / MySK are this visor's identity (the publisher feed-PK
	// for every pair this manager creates).
	MyPK cipher.PubKey
	MySK cipher.SecKey

	// DataDir is the parent directory under which each Pair gets
	// pub/<peer>/ and sub/<peer>/ subtrees.
	DataDir string

	// InMemoryDB runs every pair's CXO tree in memory (no DataDir /
	// filesystem). Required for the browser (js/wasm) visor, where the
	// on-disk CXDS is a stub that always errors. When set, DataDir may be
	// empty and is ignored.
	InMemoryDB bool

	// Logger is optional.
	Logger *logging.Logger
}

// NewManager constructs a manager. Does not open any pairs; call
// Resume to bring up everything in the store.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Store == nil {
		return nil, errors.New("pairing: NewManager: Store required")
	}
	if cfg.DmsgC == nil {
		return nil, errors.New("pairing: NewManager: DmsgC required")
	}
	if cfg.DataDir == "" && !cfg.InMemoryDB {
		return nil, errors.New("pairing: NewManager: DataDir required (unless InMemoryDB)")
	}
	log := cfg.Logger
	if log == nil {
		log = logging.MustGetLogger("skychat-pair-manager")
	}
	return &Manager{
		store:      cfg.Store,
		dmsgC:      cfg.DmsgC,
		myPK:       cfg.MyPK,
		mySK:       cfg.MySK,
		dataDir:    cfg.DataDir,
		inMemoryDB: cfg.InMemoryDB,
		log:        log,
		pairs:      make(map[cipher.PubKey]*Pair),
	}, nil
}

// SetMessageHandler installs the callback that fires for every
// inbound peer message across every pair. Replaces any prior handler
// and is propagated to existing live pairs.
func (m *Manager) SetMessageHandler(h MessageHandler) {
	m.onMessageMu.Lock()
	m.onMessage = h
	m.onMessageMu.Unlock()

	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.pairs {
		p.SetMessageHandler(h)
	}
}

// ErrOwnKey is returned for a pairing of a visor with itself.
var ErrOwnKey = errors.New("this is your own public key, pair with the key of another visor")

// Add creates a new pending pair, persists its record, brings up the
// Pair (publisher only — Connect is the caller's choice), and
// returns it. Returns the existing Pair if one is already live for
// peerPK.
func (m *Manager) Add(peerPK cipher.PubKey) (*Pair, error) {
	if peerPK == m.myPK {
		return nil, ErrOwnKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if p, ok := m.pairs[peerPK]; ok {
		return p, nil
	}

	port, err := ComputePairPort(m.myPK, peerPK)
	if err != nil {
		return nil, fmt.Errorf("pairing: Add: %w", err)
	}

	rec := Record{
		PeerPK:        peerPK,
		Port:          port,
		Status:        StatusPending,
		EstablishedAt: time.Now().UTC(),
	}
	// A pair removed earlier keeps its epochs and generation: the peer goes on
	// sealing with them, and ignores a generation it has already passed.
	old, removed, err := m.store.Get(peerPK)
	if err == nil && removed {
		rec.Ratchet = old.Ratchet
	}
	if err := m.store.Put(rec); err != nil {
		return nil, fmt.Errorf("pairing: Add: persist: %w", err)
	}

	p, err := m.openPair(peerPK)
	if err != nil {
		// Roll back the persisted record so a retry isn't blocked
		// by a stale entry. Best-effort: a delete failure here
		// would only mean the next start sees a stale record and
		// can heal via Resume.
		if removed {
			_ = m.store.Put(old) //nolint:errcheck
		} else {
			_ = m.store.Delete(peerPK) //nolint:errcheck
		}
		return nil, err
	}
	m.pairs[peerPK] = p
	return p, nil
}

// Get returns the live Pair for peerPK, or nil + false if none.
func (m *Manager) Get(peerPK cipher.PubKey) (*Pair, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.pairs[peerPK]
	return p, ok
}

// MarkActive records that peerPK accepted. The peer serves its feed only from
// then on, so it also connects at once instead of waiting for the next try.
func (m *Manager) MarkActive(peerPK cipher.PubKey) error {
	if err := m.store.SetStatus(peerPK, StatusActive); err != nil {
		return err
	}
	if p, ok := m.Get(peerPK); ok {
		p.ConnectStart()
	}
	return nil
}

// Remove closes the pair and keeps its record as revoked. Removing a revoked
// pair again deletes the record.
func (m *Manager) Remove(peerPK cipher.PubKey) error {
	m.mu.Lock()
	p := m.pairs[peerPK]
	delete(m.pairs, peerPK)
	m.mu.Unlock()

	if p == nil {
		rec, found, err := m.store.Get(peerPK)
		if err != nil {
			return fmt.Errorf("pairing: Remove: read record: %w", err)
		}
		if found && rec.Status == StatusRevoked {
			return m.store.Delete(peerPK)
		}
	}

	var firstErr error
	if p != nil {
		if err := p.Close(); err != nil {
			firstErr = fmt.Errorf("pairing: Remove: close pair: %w", err)
		}
	}
	if err := m.store.SetStatus(peerPK, StatusRevoked); err != nil && firstErr == nil {
		firstErr = fmt.Errorf("pairing: Remove: set status: %w", err)
	}
	return firstErr
}

// Resume brings up every active record from the store. Skips revoked
// records. Pending records are also resumed (so a crash between
// invite-send and ack doesn't lose state); the caller can decide
// whether to re-send the invite.
//
// Errors on any single pair are logged and skipped — a corrupted or
// transient-unavailable pair shouldn't block the rest from coming
// up. The manager tracks how many resumed successfully.
func (m *Manager) Resume() (resumed int, err error) {
	records, err := m.store.List()
	if err != nil {
		return 0, fmt.Errorf("pairing: Resume: list: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range records {
		if rec.Status == StatusRevoked {
			continue
		}
		if _, ok := m.pairs[rec.PeerPK]; ok {
			continue
		}
		p, openErr := m.openPair(rec.PeerPK)
		if openErr != nil {
			m.log.WithError(openErr).
				WithField("peer", rec.PeerPK.Hex()).
				Warn("pairing: Resume: skip pair")
			continue
		}
		m.pairs[rec.PeerPK] = p
		resumed++

		// openPair does not subscribe to the peer's feed. A pending pair
		// connects too, so it sees the peer as soon as the peer accepts.
		p.ConnectStart()
	}
	return resumed, nil
}

// Close tears down every live pair. Does not close the store —
// callers manage the store lifetime themselves.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var firstErr error
	for pk, p := range m.pairs {
		if err := p.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(m.pairs, pk)
	}
	return firstErr
}

// openPair builds a Pair for peerPK. Caller must hold m.mu.
func (m *Manager) openPair(peerPK cipher.PubKey) (*Pair, error) {
	// Restore the ratchet from the store so a restart resumes on the
	// epoch it was already using. A record with none (new pair, or one
	// written before the ratchet existed) gets a fresh keypair from
	// Open, and the peer picks it up from our next announcement.
	var restored *RatchetState
	if rec, ok, err := m.store.Get(peerPK); err == nil && ok {
		restored = rec.Ratchet
	} else if err != nil {
		// Non-fatal: a pair that comes up with a fresh ratchet loses
		// the epochs it had derived (so old leaves stop opening) but
		// still works. Refusing to open the pair at all would be worse.
		m.log.WithError(err).WithField("peer", peerPK.Hex()).
			Warn("pairing: could not read stored ratchet state; starting a fresh ratchet for this pair")
	}
	p, err := Open(Config{
		MyPK:       m.myPK,
		MySK:       m.mySK,
		PeerPK:     peerPK,
		DmsgC:      m.dmsgC,
		DataDir:    m.dataDir,
		InMemoryDB: m.inMemoryDB,
		Logger:     m.log,
		Ratchet:    restored,
		OnRatchetChange: func(st RatchetState) {
			if err := m.store.SetRatchet(peerPK, st); err != nil {
				m.log.WithError(err).WithField("peer", peerPK.Hex()).
					Warn("pairing: persisting ratchet state failed; a restart would strand this pair on a stale epoch")
			}
		},
	})
	if err != nil {
		return nil, err
	}
	m.onMessageMu.RLock()
	if h := m.onMessage; h != nil {
		p.SetMessageHandler(h)
	}
	m.onMessageMu.RUnlock()
	return p, nil
}
