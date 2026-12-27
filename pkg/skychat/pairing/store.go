// Package pairing pkg/skychat/pairing/store.go c3-app-chat
//
// Persistence for chat pairs, one bolt bucket "pairs" from peer PK hex to JSON Record.
// Policy such as status transitions is left to the caller.
package pairing

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	bolt "github.com/0magnet/bbolt"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Status enumerates a Record's lifecycle.
type Status string

const (
	// StatusPending means our publisher exists and an invite is sent or about to be, with no
	// ack from the peer yet.
	StatusPending Status = "pending"

	// StatusActive means both sides have publishers up and are
	// subscribed to each other. Normal operating state.
	StatusActive Status = "active"

	// StatusRevoked means we tore down the pair. The record is kept, and Resume skips it.
	StatusRevoked Status = "revoked"
)

// Record is the persisted form of a chat pair.
type Record struct {
	// PeerPK is the partner visor's public key.
	PeerPK cipher.PubKey `json:"peer_pk"`

	// Port is the pair's DMSG port, ComputePairPort(myPK, peerPK). It is persisted so a change
	// to the reserved ports cannot move live pairs.
	Port uint16 `json:"port"`

	Status        Status    `json:"status"`
	EstablishedAt time.Time `json:"established_at"`
	LastMessageAt time.Time `json:"last_message_at,omitempty"`

	// Ratchet is the forward-secrecy state, nil for older records, for which Open mints one.
	// Its secrets are sealed on disk and plaintext only in memory.
	Ratchet *RatchetState `json:"ratchet,omitempty"`
}

const pairsBucket = "pairs"

// Store is a bolt-backed pair record store. Safe for concurrent use.
type Store struct {
	db *bolt.DB

	// sealer encrypts ratchet secrets on write and opens them on read. All reads and writes go
	// through it.
	sealer *recordSealer

	mu sync.RWMutex
}

// OpenStore opens or creates the bolt file at path and its parent dir. sk seals the ratchet
// secrets, and a zero key is refused.
func OpenStore(path string, sk cipher.SecKey) (*Store, error) {
	sealer, err := newRecordSealer(sk)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("pairing: mkdir parent: %w", err)
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("pairing: open bolt: %w", err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		_, e := tx.CreateBucketIfNotExists([]byte(pairsBucket))
		return e
	}); err != nil {
		_ = db.Close() //nolint:errcheck
		return nil, fmt.Errorf("pairing: init bucket: %w", err)
	}
	return &Store{db: db, sealer: sealer}, nil
}

// Close releases the bolt file handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Put writes (or replaces) the record for r.PeerPK.
func (s *Store) Put(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.PeerPK == (cipher.PubKey{}) {
		return fmt.Errorf("pairing: Put: empty PeerPK")
	}
	body, err := s.sealer.encodeRecord(r)
	if err != nil {
		return fmt.Errorf("pairing: marshal record: %w", err)
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(pairsBucket))
		return b.Put([]byte(r.PeerPK.Hex()), body)
	})
}

// Get returns the record for peerPK and a boolean indicating presence.
func (s *Store) Get(peerPK cipher.PubKey) (Record, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		r     Record
		found bool
	)
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(pairsBucket))
		raw := b.Get([]byte(peerPK.Hex()))
		if raw == nil {
			return nil
		}
		found = true
		var derr error
		r, derr = s.sealer.decodeRecord(raw)
		return derr
	})
	return r, found, err
}

// List returns every persisted record. Order is bolt's bucket-sorted
// order (lexicographic on hex peer PK).
func (s *Store) List() ([]Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Record
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(pairsBucket))
		return b.ForEach(func(_, v []byte) error {
			// A record whose secrets won't open still lists with its metadata, and Resume mints it a
			// fresh ratchet.
			r, derr := s.sealer.decodeRecord(v)
			if derr != nil && r.PeerPK == (cipher.PubKey{}) {
				return derr
			}
			out = append(out, r)
			return nil
		})
	})
	return out, err
}

// Delete removes the record for peerPK. No-op if absent.
func (s *Store) Delete(peerPK cipher.PubKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(pairsBucket))
		return b.Delete([]byte(peerPK.Hex()))
	})
}

// update is the read-modify-write helper for field setters. It runs in one transaction and
// through the sealer, so setters neither lose writes nor strip ratchet secrets.
func (s *Store) update(peerPK cipher.PubKey, who string, mutate func(*Record)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(pairsBucket))
		raw := b.Get([]byte(peerPK.Hex()))
		if raw == nil {
			return fmt.Errorf("pairing: %s: no record for %s", who, peerPK.Hex())
		}
		r, err := s.sealer.decodeRecord(raw)
		if err != nil && r.PeerPK == (cipher.PubKey{}) {
			return err
		}
		mutate(&r)
		body, err := s.sealer.encodeRecord(r)
		if err != nil {
			return err
		}
		return b.Put([]byte(peerPK.Hex()), body)
	})
}

// SetStatus updates only the Status field of an existing record.
// Returns an error if no record exists for peerPK.
func (s *Store) SetStatus(peerPK cipher.PubKey, status Status) error {
	return s.update(peerPK, "SetStatus", func(r *Record) { r.Status = status })
}

// MarkMessage updates LastMessageAt to the given timestamp without
// touching other fields.
func (s *Store) MarkMessage(peerPK cipher.PubKey, ts time.Time) error {
	return s.update(peerPK, "MarkMessage", func(r *Record) { r.LastMessageAt = ts })
}

// SetRatchet persists ratchet state on every change. A lost save leaves a secret the peer
// never saw, so messages fail until both sides rotate past it.
func (s *Store) SetRatchet(peerPK cipher.PubKey, st RatchetState) error {
	return s.update(peerPK, "SetRatchet", func(r *Record) {
		snap := st
		r.Ratchet = &snap
	})
}
