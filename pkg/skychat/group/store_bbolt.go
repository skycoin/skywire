//go:build !js

// Package group pkg/skychat/group/store_bbolt.go c3-app-chat
//
// bbolt persistence of chat groups for native builds, one "groups" bucket of UUID to JSON
// Record. js/wasm uses store_memory.go with the same API.
package group

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	bolt "github.com/0magnet/bbolt"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/util/bbolthealth"
)

const groupsBucket = "groups"

// joinReqsBucket holds join requests keyed "<groupID>/<requesterPKHex>". Group IDs have no
// "/", so a prefix scan is exact.
const joinReqsBucket = "group_join_requests"

// joinReqKey builds the composite key for a request.
func joinReqKey(groupID string, pk cipher.PubKey) []byte {
	return []byte(groupID + "/" + pk.Hex())
}

// joinReqPrefix is the scan prefix for every request against a group.
func joinReqPrefix(groupID string) []byte {
	return []byte(groupID + "/")
}

// Store is a bolt-backed group record store. Safe for concurrent use.
type Store struct {
	db *bolt.DB
	mu sync.RWMutex
	// sealer encrypts the record's key material at rest. Required — see
	// store_seal.go for why there is no plaintext fallback.
	sealer *recordSealer
	// migrated counts records OpenStore re-sealed on this open. Written
	// once before the store is handed to any caller, so it needs no lock.
	migrated int
}

// OpenStore opens or creates the bolt file and its parent dir. sk is required to seal group
// keys at rest, and records from another visor's key will not open.
func OpenStore(path string, sk cipher.SecKey) (*Store, error) {
	sealer, err := newRecordSealer(sk)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("group: mkdir parent: %w", err)
	}
	// Group records are recoverable by re-subscribing, so recreate a corrupt db, not crash-loop.
	if err := bbolthealth.RepairIfCorrupt(path); err != nil {
		return nil, fmt.Errorf("group: integrity-check %s: %w", path, err)
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("group: open bolt: %w", err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		if _, e := tx.CreateBucketIfNotExists([]byte(groupsBucket)); e != nil {
			return e
		}
		_, e := tx.CreateBucketIfNotExists([]byte(joinReqsBucket))
		return e
	}); err != nil {
		_ = db.Close() //nolint:errcheck
		return nil, fmt.Errorf("group: init bucket: %w", err)
	}
	st := &Store{db: db, sealer: sealer}
	// Re-seal plaintext left by older builds, or untouched groups would keep clear keys forever.
	if n, mErr := st.sealLegacyRecords(); mErr != nil {
		_ = db.Close() //nolint:errcheck
		return nil, fmt.Errorf("group: sealing existing group keys: %w", mErr)
	} else if n > 0 {
		st.migrated = n
	}
	return st, nil
}

// MigratedRecords returns how many plaintext records OpenStore re-sealed, for the log.
func (s *Store) MigratedRecords() int {
	if s == nil {
		return 0
	}
	return s.migrated
}

// sealLegacyRecords rewrites every record with clear key material in one transaction, so an
// interrupted upgrade re-seals all or none.
func (s *Store) sealLegacyRecords() (int, error) {
	var n int
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(groupsBucket))
		type pending struct {
			key  []byte
			body []byte
		}
		var writes []pending
		if err := b.ForEach(func(k, v []byte) error {
			var r Record
			// Read the raw JSON directly: decodeRecord would try to open
			// blobs, and here we specifically want the pre-seal shape.
			if err := json.Unmarshal(v, &r); err != nil {
				return nil // leave undecodable rows alone
			}
			if !hasPlaintextKeys(r) {
				return nil
			}
			body, err := s.encodeRecord(r)
			if err != nil {
				return err
			}
			writes = append(writes, pending{key: append([]byte(nil), k...), body: body})
			return nil
		}); err != nil {
			return err
		}
		for _, w := range writes {
			if err := b.Put(w.key, w.body); err != nil {
				return err
			}
		}
		n = len(writes)
		return nil
	})
	return n, err
}

// Close releases the bolt file handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Put writes the record for r.ID. Replay watermarks are merged, or a stale read-modify-Put
// would lower them and let a replayed add re-admit an evicted member.
func (s *Store) Put(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.ID == "" {
		return fmt.Errorf("group: Put: empty ID")
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(groupsBucket))
		if raw := b.Get([]byte(r.ID)); raw != nil {
			var prev Record
			// Watermarks and Kind are not sealed, so raw JSON works even for a record we cannot open.
			if err := json.Unmarshal(raw, &prev); err == nil {
				r.MutationSeen = mergeWatermarks(prev.MutationSeen, r.MutationSeen)
				r.Status = statusAfterWrite(prev.Status, r.Status)
				// Checked here because every write passes through. See checkKindStable.
				if err := checkKindStable(r.ID, prev.Kind, r.Kind); err != nil {
					return err
				}
			}
		}
		body, err := s.encodeRecord(r)
		if err != nil {
			return fmt.Errorf("group: marshal record: %w", err)
		}
		return b.Put([]byte(r.ID), body)
	})
}

// Get returns the record for id and a boolean indicating presence.
func (s *Store) Get(id string) (Record, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		r     Record
		found bool
	)
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(groupsBucket))
		raw := b.Get([]byte(id))
		if raw == nil {
			return nil
		}
		found = true
		return s.decodeRecord(raw, &r)
	})
	// Records from before the Admins field have nil Admins, so normalize on every read.
	r.EnsureFounderInAdmins()
	r.EnsureKind()
	return r, found, err
}

// List returns every persisted record. Order is bolt's bucket-sorted
// order (lexicographic on the UUID string).
func (s *Store) List() ([]Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Record
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(groupsBucket))
		return b.ForEach(func(_, v []byte) error {
			var r Record
			if err := s.decodeRecord(v, &r); err != nil {
				return err
			}
			// Normalize as Get does, so List returns the same admin and kind shape.
			r.EnsureFounderInAdmins()
			r.EnsureKind()
			out = append(out, r)
			return nil
		})
	})
	return out, err
}

// Delete removes the record for id. No-op if absent.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(groupsBucket))
		return b.Delete([]byte(id))
	})
}

// SetStatus updates only the Status field of an existing record.
// Returns an error if no record exists for id.
func (s *Store) SetStatus(id string, status Status) error {
	return s.update(id, func(r *Record) {
		r.Status = status
	})
}

// MarkMessage updates LastMessageAt to the given timestamp.
func (s *Store) MarkMessage(id string, ts time.Time) error {
	return s.update(id, func(r *Record) {
		r.LastMessageAt = ts
	})
}

// SetMembers replaces the Members slice. On the owner the next push sets the allowlist.
func (s *Store) SetMembers(id string, members []cipher.PubKey) error {
	return s.update(id, func(r *Record) {
		r.Members = members
	})
}

// SetRoster replaces Members and Admins in one transaction and leaves Status
// alone, so a roster save racing Leave or Delete cannot undo either.
func (s *Store) SetRoster(id string, members, admins []cipher.PubKey) error {
	return s.update(id, func(r *Record) {
		r.Members = members
		r.Admins = admins
		r.EnsureFounderInAdmins()
	})
}

// SetStatusUnlessTerminal sets Status only while the group is not over, so a
// reconnect that finishes after Leave or Delete does not reopen the group.
func (s *Store) SetStatusUnlessTerminal(id string, status Status) error {
	return s.update(id, func(r *Record) {
		if !r.Status.Terminal() {
			r.Status = status
		}
	})
}

// SetModeration persists a converged moderation snapshot.
func (s *Store) SetModeration(id string, st ModState) error {
	return s.update(id, func(r *Record) { st.applyTo(r) })
}

// SetKeyState persists a rotated group key and the retired ring inside one transaction, so
// it cannot overwrite a concurrent roster or moderation change.
func (s *Store) SetKeyState(id string, st KeyState) error {
	return s.update(id, func(r *Record) { st.applyTo(r) })
}

// SetMutationSeen merges replay watermarks, since a stale snapshot must never move one back.
func (s *Store) SetMutationSeen(id string, seen map[string]time.Time) error {
	return s.update(id, func(r *Record) { r.MutationSeen = mergeWatermarks(r.MutationSeen, seen) })
}

// PutJoinRequest writes (or replaces) a join request.
func (s *Store) PutJoinRequest(req JoinRequest) error {
	if req.GroupID == "" || req.PK == (cipher.PubKey{}) {
		return fmt.Errorf("group: PutJoinRequest: group id and pk required")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("group: marshal join request: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(joinReqsBucket)).Put(joinReqKey(req.GroupID, req.PK), body)
	})
}

// GetJoinRequest returns the request for (groupID, pk) if one exists.
func (s *Store) GetJoinRequest(groupID string, pk cipher.PubKey) (JoinRequest, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		req   JoinRequest
		found bool
	)
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket([]byte(joinReqsBucket)).Get(joinReqKey(groupID, pk))
		if raw == nil {
			return nil
		}
		found = true
		return json.Unmarshal(raw, &req)
	})
	return req, found, err
}

// ListJoinRequests returns every request recorded against groupID,
// newest first so an admin's queue reads top-down.
func (s *Store) ListJoinRequests(groupID string) ([]JoinRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []JoinRequest
	err := s.db.View(func(tx *bolt.Tx) error {
		cur := tx.Bucket([]byte(joinReqsBucket)).Cursor()
		prefix := joinReqPrefix(groupID)
		for k, v := cur.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, v = cur.Next() {
			var req JoinRequest
			if err := json.Unmarshal(v, &req); err != nil {
				return err
			}
			out = append(out, req)
		}
		return nil
	})
	sortJoinRequests(out)
	return out, err
}

// DeleteJoinRequests drops every request against groupID. Called when
// the group is deleted or left so the queue doesn't outlive its group.
func (s *Store) DeleteJoinRequests(groupID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(joinReqsBucket))
		cur := b.Cursor()
		prefix := joinReqPrefix(groupID)
		// Collect first, then delete: mutating through a cursor while
		// iterating it is undefined in bbolt.
		var keys [][]byte
		for k, _ := cur.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = cur.Next() {
			keys = append(keys, append([]byte(nil), k...))
		}
		for _, k := range keys {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}

// update loads the record for id under the write lock, applies fn and saves it. It errors if
// there is no record.
func (s *Store) update(id string, fn func(*Record)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(groupsBucket))
		raw := b.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("group: no record for %s", id)
		}
		var r Record
		// Open the keys before fn and re-seal after, so a roster change keeps the key and
		// SetKeyState can hand in plaintext.
		if err := s.decodeRecord(raw, &r); err != nil {
			return err
		}
		prev := r.Status
		fn(&r)
		r.Status = statusAfterWrite(prev, r.Status)
		body, err := s.encodeRecord(r)
		if err != nil {
			return err
		}
		return b.Put([]byte(id), body)
	})
}
