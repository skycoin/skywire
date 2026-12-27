// Package history pkg/skychat/history/store_bolt.go c3-app-chat
//
// BoltStore is the durable Store. Under js the 0magnet/bbolt fork reads the file through the
// host filesystem instead of mmap.
package history

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	bolt "github.com/0magnet/bbolt"
)

// BoltStore persists messages in bucket "messages", one sub-bucket per peer PK hex, keyed by
// big-endian ns timestamp so eviction takes the oldest first.
type BoltStore struct {
	db     *bolt.DB
	limits Limits

	// Rate limit state, a count of accepted messages in the current minute for each peer.
	rateMu       sync.Mutex
	rateWindow   time.Time            // start of current 1-minute window
	rateCount    map[string]int       // peer -> count in current window
	peerLastSeen map[string]time.Time // for GC of rateCount map

	// background sweep
	done      chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

const (
	messagesBucket = "messages"
	// groupsBucket holds group messages by group ID and timestamp, apart from 1:1 so queries
	// cannot mix them.
	groupsBucket = "groups"
	// seenBucket holds a bucket per peer whose keys are the ids MarkSeen got.
	seenBucket = "seen"
)

// NewBoltStore opens (or creates) a BoltDB file at path and returns a Store.
// The parent directory is created if it doesn't exist.
func NewBoltStore(path string, limits Limits) (*BoltStore, error) {
	if err := limits.Validate(); err != nil {
		return nil, fmt.Errorf("invalid limits: %w", err)
	}

	// Ensure parent dir exists.
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}

	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open bolt: %w", err)
	}

	if err := db.Update(func(tx *bolt.Tx) error {
		if _, e := tx.CreateBucketIfNotExists([]byte(messagesBucket)); e != nil {
			return e
		}
		if _, e := tx.CreateBucketIfNotExists([]byte(groupsBucket)); e != nil {
			return e
		}
		_, e := tx.CreateBucketIfNotExists([]byte(seenBucket))
		return e
	}); err != nil {
		_ = db.Close() //nolint:errcheck
		return nil, fmt.Errorf("init bucket: %w", err)
	}

	s := &BoltStore{
		db:           db,
		limits:       limits,
		rateWindow:   time.Now().UTC().Truncate(time.Minute),
		rateCount:    make(map[string]int),
		peerLastSeen: make(map[string]time.Time),
		done:         make(chan struct{}),
	}

	if limits.TTL > 0 {
		s.wg.Add(1)
		go s.sweepLoop()
	}
	return s, nil
}

// capReached reports whether the pages in use reach the cap. The file itself never
// shrinks, so its size would keep a store full after messages are deleted.
func (s *BoltStore) capReached() bool {
	if s.limits.TotalCapBytes <= 0 {
		return false
	}
	var used int64
	err := s.db.View(func(tx *bolt.Tx) error {
		used = tx.Size()
		return nil
	})
	stats := s.db.Stats()
	used -= int64(stats.FreePageN+stats.PendingPageN) * int64(s.db.Info().PageSize)
	return err == nil && used >= s.limits.TotalCapBytes
}

// Append implements Store.
func (s *BoltStore) Append(msg Message) error {
	if msg.Peer == "" {
		return ErrEmptyPeer
	}
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now().UTC()
	}

	if s.limits.MaxMessageSize > 0 && len(msg.Text) > s.limits.MaxMessageSize {
		return ErrTooLarge
	}

	if s.limits.WhitelistOnly {
		if !s.limits.Whitelist[msg.Peer] {
			return ErrNotWhitelisted
		}
	}

	if !s.acceptRate(msg.Peer) {
		return ErrRateLimited
	}

	if s.capReached() {
		return ErrStorageFull
	}

	raw, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal message: %w", err)
	}

	return s.db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(messagesBucket))
		peerBkt, err := root.CreateBucketIfNotExists([]byte(msg.Peer))
		if err != nil {
			return err
		}

		// Key = big-endian nanoseconds. Resolve collisions by incrementing.
		key := tsKey(msg.Timestamp)
		for peerBkt.Get(key) != nil {
			key = nextKey(key)
		}
		if err := peerBkt.Put(key, raw); err != nil {
			return err
		}

		// Enforce per-peer cap via FIFO eviction of oldest.
		if s.limits.PerPeerCap > 0 {
			if _, err := evictOldest(peerBkt, s.limits.PerPeerCap); err != nil {
				return err
			}
		}
		return nil
	})
}

// acceptRate reports whether peer is within its rate for the current minute.
func (s *BoltStore) acceptRate(peer string) bool {
	if s.limits.PerPeerRatePerMin == 0 {
		return true
	}
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	now := time.Now().UTC()
	currentWindow := now.Truncate(time.Minute)
	if currentWindow.After(s.rateWindow) {
		// Rolled over to a new minute — reset counts.
		s.rateWindow = currentWindow
		s.rateCount = make(map[string]int, len(s.rateCount))
	}

	s.peerLastSeen[peer] = now
	// Opportunistic GC of stale rate tracking state.
	if len(s.peerLastSeen) > 1024 {
		cutoff := now.Add(-10 * time.Minute)
		for p, t := range s.peerLastSeen {
			if t.Before(cutoff) {
				delete(s.peerLastSeen, p)
			}
		}
	}

	if s.rateCount[peer] >= s.limits.PerPeerRatePerMin {
		return false
	}
	s.rateCount[peer]++
	return true
}

// ListByPeer implements Store.
func (s *BoltStore) ListByPeer(peer string, limit int) ([]Message, error) {
	if peer == "" {
		return nil, ErrEmptyPeer
	}
	var out []Message
	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(messagesBucket))
		peerBkt := root.Bucket([]byte(peer))
		if peerBkt == nil {
			return nil
		}
		return iterateForward(peerBkt, limit, &out)
	})
	return out, err
}

// Seen implements Store.
func (s *BoltStore) Seen(peer, id string) (bool, error) {
	if peer == "" || id == "" {
		return false, ErrEmptyPeer
	}
	var seen bool
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(seenBucket)).Bucket([]byte(peer))
		seen = b != nil && b.Get([]byte(id)) != nil
		return nil
	})
	return seen, err
}

// MarkSeen implements Store.
func (s *BoltStore) MarkSeen(peer, id string) (bool, error) {
	if peer == "" || id == "" {
		return false, ErrEmptyPeer
	}
	before, err := s.Seen(peer, id)
	if before || err != nil {
		return before, err
	}
	return false, s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.Bucket([]byte(seenBucket)).CreateBucketIfNotExists([]byte(peer))
		if err != nil {
			return err
		}
		return b.Put([]byte(id), []byte{1})
	})
}

// DeleteByID implements Store with a linear walk of the peer bucket, bounded by PerPeerCap,
// so no ID index is kept.
func (s *BoltStore) DeleteByID(peer, id string) (bool, error) {
	if peer == "" {
		return false, ErrEmptyPeer
	}
	if id == "" {
		return false, nil
	}
	var found bool
	err := s.db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(messagesBucket))
		peerBkt := root.Bucket([]byte(peer))
		if peerBkt == nil {
			return nil
		}
		// Collect first: cursor-returned slices are invalid after a Delete
		// within the same iteration (same reason sweep copies its keys).
		var victims [][]byte
		c := peerBkt.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var msg Message
			if err := json.Unmarshal(v, &msg); err != nil {
				continue
			}
			if !msg.hasID(id) {
				continue
			}
			kk := make([]byte, len(k))
			copy(kk, k)
			victims = append(victims, kk)
		}
		for _, k := range victims {
			if err := peerBkt.Delete(k); err != nil {
				return err
			}
			found = true
		}
		// Drop an emptied bucket, or Peers would still list the conversation.
		if first, _ := peerBkt.Cursor().First(); found && first == nil {
			return root.DeleteBucket([]byte(peer))
		}
		return nil
	})
	return found, err
}

// DeletePeer implements Store: the peer's whole bucket goes, in one
// transaction.
func (s *BoltStore) DeletePeer(peer string) (int, error) {
	if peer == "" {
		return 0, ErrEmptyPeer
	}
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(messagesBucket))
		peerBkt := root.Bucket([]byte(peer))
		if peerBkt == nil {
			return nil
		}
		c := peerBkt.Cursor()
		for k, _ := c.First(); k != nil; k, _ = c.Next() {
			n++
		}
		return root.DeleteBucket([]byte(peer))
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// ListRecent implements Store by merging every peer bucket. Large data would need a global
// timestamp index.
func (s *BoltStore) ListRecent(limit int) ([]Message, error) {
	var all []Message
	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(messagesBucket))
		return root.ForEachBucket(func(k []byte) error {
			peerBkt := root.Bucket(k)
			if peerBkt == nil {
				return nil
			}
			return iterateForward(peerBkt, 0, &all)
		})
	})
	if err != nil {
		return nil, err
	}
	// Sort by timestamp ascending (newest last).
	sortByTimestamp(all)
	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, nil
}

// Peers implements Store. Empty buckets left by TTL sweep or eviction are skipped, or they
// show as a "New conversation".
func (s *BoltStore) Peers() ([]string, error) {
	var peers []string
	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(messagesBucket))
		return root.ForEachBucket(func(k []byte) error {
			peerBkt := root.Bucket(k)
			if peerBkt == nil {
				return nil
			}
			if first, _ := peerBkt.Cursor().First(); first == nil {
				return nil
			}
			peers = append(peers, string(k))
			return nil
		})
	})
	return peers, err
}

// AppendGroup implements Store. Limits key on GroupID, and TotalCapBytes covers 1:1 and
// group buckets together.
func (s *BoltStore) AppendGroup(msg GroupMessage) error {
	if msg.GroupID == "" {
		return ErrEmptyPeer
	}
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now().UTC()
	}

	if s.limits.MaxMessageSize > 0 && len(msg.Text) > s.limits.MaxMessageSize {
		return ErrTooLarge
	}

	if s.limits.WhitelistOnly {
		if !s.limits.Whitelist[msg.GroupID] {
			return ErrNotWhitelisted
		}
	}

	// A replayed feed or a second backfill peer delivers a message again.
	// Checked before the rate limit so replays do not spend its budget.
	var stored bool
	if err := s.db.View(func(tx *bolt.Tx) error {
		gBkt := tx.Bucket([]byte(groupsBucket)).Bucket([]byte(msg.GroupID))
		if gBkt != nil {
			_, stored = groupBucketFreeKey(gBkt, msg)
		}
		return nil
	}); err != nil {
		return err
	}
	if stored {
		return nil
	}

	if !s.acceptRate(msg.GroupID) {
		return ErrRateLimited
	}

	if s.capReached() {
		return ErrStorageFull
	}

	raw, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal group message: %w", err)
	}

	return s.db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(groupsBucket))
		gBkt, err := root.CreateBucketIfNotExists([]byte(msg.GroupID))
		if err != nil {
			return err
		}

		key, stored := groupBucketFreeKey(gBkt, msg)
		if stored {
			return nil
		}
		if err := gBkt.Put(key, raw); err != nil {
			return err
		}

		if s.limits.PerPeerCap > 0 {
			if _, err := evictOldest(gBkt, s.limits.PerPeerCap); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListByGroup implements Store, newest last. limit <= 0 returns all, and an empty groupID
// returns nothing.
func (s *BoltStore) ListByGroup(groupID string, limit int) ([]GroupMessage, error) {
	if groupID == "" {
		return nil, nil
	}
	var msgs []GroupMessage
	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(groupsBucket))
		gBkt := root.Bucket([]byte(groupID))
		if gBkt == nil {
			return nil
		}
		return iterateGroupForward(gBkt, limit, func(m GroupMessage) error {
			msgs = append(msgs, m)
			return nil
		})
	})
	return msgs, err
}

// ListGroupBefore implements Store by walking backwards from before, excluding it, so the
// cost is O(limit).
func (s *BoltStore) ListGroupBefore(groupID string, before time.Time, limit int) ([]GroupMessage, error) {
	if groupID == "" {
		return nil, nil
	}
	var msgs []GroupMessage
	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(groupsBucket))
		gBkt := root.Bucket([]byte(groupID))
		if gBkt == nil {
			return nil
		}
		cur := gBkt.Cursor()
		var k, v []byte
		if before.IsZero() || before.UnixNano() <= 0 {
			// Zero means newest. A negative UnixNano would wrap to a key after all others.
			k, v = cur.Last()
		} else {
			k, v = cur.Seek(tsKey(before)) //nolint
			if k == nil {
				k, v = cur.Last()
			} else {
				k, v = cur.Prev()
			}
		}
		seen := make(map[string]bool)
		for ; k != nil; k, v = cur.Prev() {
			var m GroupMessage
			if err := json.Unmarshal(v, &m); err != nil || groupMessageRepeated(seen, m) {
				continue
			}
			msgs = append(msgs, m)
			if limit > 0 && len(msgs) >= limit {
				break
			}
		}
		// Collected newest-first by the backward walk; flip so newest is
		// last, matching ListByGroup.
		for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
			msgs[i], msgs[j] = msgs[j], msgs[i]
		}
		return nil
	})
	return msgs, err
}

// ListGroupSince implements Store by seeking past since, which is excluded. It returns nil
// for an unknown group.
func (s *BoltStore) ListGroupSince(groupID string, since time.Time) ([]GroupMessage, error) {
	if groupID == "" {
		return nil, nil
	}
	var msgs []GroupMessage
	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(groupsBucket))
		gBkt := root.Bucket([]byte(groupID))
		if gBkt == nil {
			return nil
		}
		cur := gBkt.Cursor()
		var k, v []byte
		if since.IsZero() || since.UnixNano() < 0 {
			// A zero since starts at First, since its negative UnixNano would sort after every key.
			k, v = cur.First()
		} else {
			// Seek to tsKey(since)+1, the first key strictly newer than since.
			boundary := nextKey(tsKey(since))
			k, v = cur.Seek(boundary)
		}
		seen := make(map[string]bool)
		for ; k != nil; k, v = cur.Next() {
			var m GroupMessage
			if err := json.Unmarshal(v, &m); err != nil || groupMessageRepeated(seen, m) {
				continue
			}
			// An old stored replay of the cursor message sits one key past it.
			if !since.IsZero() && !m.Timestamp.After(since) {
				continue
			}
			msgs = append(msgs, m)
		}
		return nil
	})
	return msgs, err
}

// Groups implements Store. Returns the set of group IDs that have any
// stored messages — symmetric with Peers() for the 1:1 store.
func (s *BoltStore) Groups() ([]string, error) {
	var groups []string
	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(groupsBucket))
		return root.ForEachBucket(func(k []byte) error {
			groups = append(groups, string(k))
			return nil
		})
	})
	return groups, err
}

// DeleteGroup implements Store: the group's whole bucket goes, in one
// transaction.
func (s *BoltStore) DeleteGroup(groupID string) (int, error) {
	if groupID == "" {
		return 0, ErrEmptyPeer
	}
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(groupsBucket))
		gBkt := root.Bucket([]byte(groupID))
		if gBkt == nil {
			return nil
		}
		c := gBkt.Cursor()
		for k, _ := c.First(); k != nil; k, _ = c.Next() {
			n++
		}
		return root.DeleteBucket([]byte(groupID))
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// DeleteGroupMessage erases copies of senderPK's message at ts whose text satisfies match,
// and returns the count. Used for admin removal.
func (s *BoltStore) DeleteGroupMessage(groupID, senderPK string, ts time.Time, match func(text string) bool) (int, error) {
	if groupID == "" {
		return 0, ErrEmptyPeer
	}
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		gBkt := tx.Bucket([]byte(groupsBucket)).Bucket([]byte(groupID))
		if gBkt == nil {
			return nil
		}
		var doomed [][]byte
		for key, v := tsKey(ts), gBkt.Get(tsKey(ts)); v != nil; key, v = nextKey(key), gBkt.Get(nextKey(key)) {
			var m GroupMessage
			if json.Unmarshal(v, &m) == nil && m.SenderPK == senderPK && m.Timestamp.Equal(ts) && match(m.Text) {
				doomed = append(doomed, key)
			}
		}
		for _, key := range doomed {
			if err := gBkt.Delete(key); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// iterateGroupForward is iterateForward for GroupMessage records.
func iterateGroupForward(bkt *bolt.Bucket, limit int, fn func(GroupMessage) error) error {
	seen := make(map[string]bool)
	if limit > 0 {
		cur := bkt.Cursor()
		var collected []GroupMessage
		for k, v := cur.Last(); k != nil; k, v = cur.Prev() {
			var m GroupMessage
			if err := json.Unmarshal(v, &m); err != nil || groupMessageRepeated(seen, m) {
				continue
			}
			collected = append(collected, m)
			if len(collected) >= limit {
				break
			}
		}
		// Reverse so newest is last.
		for i, j := 0, len(collected)-1; i < j; i, j = i+1, j-1 {
			collected[i], collected[j] = collected[j], collected[i]
		}
		for _, m := range collected {
			if err := fn(m); err != nil {
				return err
			}
		}
		return nil
	}
	return bkt.ForEach(func(_, v []byte) error {
		var m GroupMessage
		if err := json.Unmarshal(v, &m); err != nil || groupMessageRepeated(seen, m) {
			return nil
		}
		return fn(m)
	})
}

// groupMessageRepeated reports whether m was already seen in this walk and
// records it. Builds before the AppendGroup check stored replays as rows.
func groupMessageRepeated(seen map[string]bool, m GroupMessage) bool {
	key := groupMessageKey(m)
	if seen[key] {
		return true
	}
	seen[key] = true
	return false
}

// groupBucketFreeKey returns the key AppendGroup would write m under, and
// whether m is already stored in the run of keys from its timestamp.
func groupBucketFreeKey(bkt *bolt.Bucket, m GroupMessage) ([]byte, bool) {
	want := groupMessageKey(m)
	key := tsKey(m.Timestamp)
	for v := bkt.Get(key); v != nil; v = bkt.Get(key) {
		var existing GroupMessage
		if json.Unmarshal(v, &existing) == nil && groupMessageKey(existing) == want {
			return key, true
		}
		key = nextKey(key)
	}
	return key, false
}

// Import implements Store in one transaction, since a half-applied migration is worse than a
// failed one.
func (s *BoltStore) Import(msgs []Message, groups []GroupMessage) (ImportResult, error) {
	var res ImportResult
	if len(msgs) == 0 && len(groups) == 0 {
		return res, nil
	}

	now := time.Now().UTC()
	cutoff, expires := s.limits.expiryCutoff(now)

	// Check the cap once, as the file only grows here. A full store takes nothing.
	if s.capReached() {
		res.Rejected = len(msgs) + len(groups)
		return res, ErrStorageFull
	}

	byPeer := make(map[string][]Message)
	for _, m := range msgs {
		if !s.acceptImport(m.Peer, m.Text) {
			res.Rejected++
			continue
		}
		if m.Timestamp.IsZero() {
			m.Timestamp = now
		}
		byPeer[m.Peer] = append(byPeer[m.Peer], m)
	}

	byGroup := make(map[string][]GroupMessage)
	for _, m := range groups {
		if !s.acceptImport(m.GroupID, m.Text) {
			res.Rejected++
			continue
		}
		if m.Timestamp.IsZero() {
			m.Timestamp = now
		}
		byGroup[m.GroupID] = append(byGroup[m.GroupID], m)
	}

	// Counted inside the transaction but kept out of res until it commits:
	// a rolled-back import must not report rows it did not store.
	var applied ImportResult
	err := s.db.Update(func(tx *bolt.Tx) error {
		applied = ImportResult{}

		root := tx.Bucket([]byte(messagesBucket))
		for peer, batch := range byPeer {
			bkt, err := root.CreateBucketIfNotExists([]byte(peer))
			if err != nil {
				return err
			}
			seen := make(map[string]bool)
			if err := bkt.ForEach(func(_, raw []byte) error {
				var existing Message
				if json.Unmarshal(raw, &existing) == nil {
					seen[messageKey(existing)] = true
				}
				return nil
			}); err != nil {
				return err
			}
			for _, m := range batch {
				key := messageKey(m)
				if seen[key] {
					applied.Duplicates++
					continue
				}
				raw, err := json.Marshal(m)
				if err != nil {
					applied.Rejected++
					continue
				}
				if err := putAtTimestamp(bkt, m.Timestamp, raw); err != nil {
					return err
				}
				seen[key] = true
				applied.Messages++
				if expires && m.Timestamp.Before(cutoff) {
					applied.Expiring++
				}
			}
			if s.limits.PerPeerCap > 0 {
				dropped, err := evictOldest(bkt, s.limits.PerPeerCap)
				if err != nil {
					return err
				}
				applied.Evicted += dropped
			}
		}

		groupRoot := tx.Bucket([]byte(groupsBucket))
		for id, batch := range byGroup {
			bkt, err := groupRoot.CreateBucketIfNotExists([]byte(id))
			if err != nil {
				return err
			}
			seen := make(map[string]bool)
			if err := bkt.ForEach(func(_, raw []byte) error {
				var existing GroupMessage
				if json.Unmarshal(raw, &existing) == nil {
					seen[groupMessageKey(existing)] = true
				}
				return nil
			}); err != nil {
				return err
			}
			for _, m := range batch {
				key := groupMessageKey(m)
				if seen[key] {
					applied.Duplicates++
					continue
				}
				raw, err := json.Marshal(m)
				if err != nil {
					applied.Rejected++
					continue
				}
				if err := putAtTimestamp(bkt, m.Timestamp, raw); err != nil {
					return err
				}
				seen[key] = true
				applied.GroupMessages++
				if expires && m.Timestamp.Before(cutoff) {
					applied.Expiring++
				}
			}
			if s.limits.PerPeerCap > 0 {
				dropped, err := evictOldest(bkt, s.limits.PerPeerCap)
				if err != nil {
					return err
				}
				applied.Evicted += dropped
			}
		}
		return nil
	})
	if err != nil {
		return ImportResult{}, err
	}

	res.Messages = applied.Messages
	res.GroupMessages = applied.GroupMessages
	res.Duplicates = applied.Duplicates
	res.Expiring = applied.Expiring
	res.Evicted = applied.Evicted
	res.Rejected += applied.Rejected

	return res, nil
}

// acceptImport checks for a conversation, size cap and whitelist. It skips the RATE limit on
// purpose, see Store.Import.
func (s *BoltStore) acceptImport(key, text string) bool {
	switch {
	case key == "":
		return false
	case s.limits.MaxMessageSize > 0 && len(text) > s.limits.MaxMessageSize:
		return false
	case s.limits.WhitelistOnly && !s.limits.Whitelist[key]:
		return false
	default:
		return true
	}
}

// putAtTimestamp writes raw under ts, stepping past taken keys as Append does, since the
// timestamp is the key.
func putAtTimestamp(bkt *bolt.Bucket, ts time.Time, raw []byte) error {
	key := tsKey(ts)
	for bkt.Get(key) != nil {
		key = nextKey(key)
	}
	return bkt.Put(key, raw)
}

// Close implements Store. It is idempotent, as shutdown paths may close twice and closing
// s.done twice would panic.
func (s *BoltStore) Close() error {
	s.closeOnce.Do(func() {
		close(s.done)
		s.wg.Wait()
		s.closeErr = s.db.Close()
	})
	return s.closeErr
}

func (s *BoltStore) sweepLoop() {
	defer s.wg.Done()

	// Run every 10 minutes or at TTL/10, whichever is smaller.
	interval := 10 * time.Minute
	if s.limits.TTL/10 < interval {
		interval = max(s.limits.TTL/10, time.Minute)
	}
	t := time.NewTicker(interval)
	defer t.Stop()

	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			s.sweep(context.Background())
		}
	}
}

// sweep removes messages older than the TTL.
func (s *BoltStore) sweep(_ context.Context) {
	cutoff := time.Now().UTC().Add(-s.limits.TTL)
	cutoffKey := tsKey(cutoff)

	_ = s.db.Update(func(tx *bolt.Tx) error { //nolint:errcheck
		root := tx.Bucket([]byte(messagesBucket))
		return root.ForEachBucket(func(k []byte) error {
			peerBkt := root.Bucket(k)
			if peerBkt == nil {
				return nil
			}
			cur := peerBkt.Cursor()
			var expired [][]byte
			for kk, _ := cur.First(); kk != nil && lessOrEqual(kk, cutoffKey); kk, _ = cur.Next() {
				// copy because cursor-returned slices are invalid after Delete
				kc := make([]byte, len(kk))
				copy(kc, kk)
				expired = append(expired, kc)
			}
			for _, kk := range expired {
				if err := peerBkt.Delete(kk); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// --- helpers -----------------------------------------------------------------

func tsKey(t time.Time) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(t.UTC().UnixNano())) //nolint:gosec
	return b[:]
}

func nextKey(k []byte) []byte {
	out := make([]byte, len(k))
	copy(out, k)
	for i := len(out) - 1; i >= 0; i-- {
		out[i]++
		if out[i] != 0 {
			break
		}
	}
	return out
}

func lessOrEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	for i := range a {
		if a[i] < b[i] {
			return true
		}
		if a[i] > b[i] {
			return false
		}
	}
	return true
}

// iterateForward decodes messages in key order. If limit > 0 only the newest limit are
// returned, newest last.
func iterateForward(bkt *bolt.Bucket, limit int, out *[]Message) error {
	// If limit > 0, walk backwards first to collect the newest N then reverse,
	// to avoid loading the whole bucket.
	if limit > 0 {
		cur := bkt.Cursor()
		var collected []Message
		for k, v := cur.Last(); k != nil; k, v = cur.Prev() {
			var m Message
			if err := json.Unmarshal(v, &m); err != nil {
				continue
			}
			collected = append(collected, m)
			if len(collected) >= limit {
				break
			}
		}
		// Reverse so newest is last.
		for i, j := 0, len(collected)-1; i < j; i, j = i+1, j-1 {
			collected[i], collected[j] = collected[j], collected[i]
		}
		*out = append(*out, collected...)
		return nil
	}

	return bkt.ForEach(func(_, v []byte) error {
		var m Message
		if err := json.Unmarshal(v, &m); err != nil {
			return nil // skip unparseable
		}
		*out = append(*out, m)
		return nil
	})
}

// evictOldest deletes oldest-first down to cap and returns the count removed. It walks a
// cursor because Bucket.Stats() misses keys just inserted.
func evictOldest(bkt *bolt.Bucket, cap int) (int, error) {
	// Count current keys.
	total := 0
	_ = bkt.ForEach(func(_, _ []byte) error { //nolint:errcheck
		total++
		return nil
	})
	if total <= cap {
		return 0, nil
	}
	toRemove := total - cap
	cur := bkt.Cursor()
	var keys [][]byte
	for k, _ := cur.First(); k != nil && len(keys) < toRemove; k, _ = cur.Next() {
		kc := make([]byte, len(k))
		copy(kc, k)
		keys = append(keys, kc)
	}
	for _, k := range keys {
		if err := bkt.Delete(k); err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}

func sortByTimestamp(msgs []Message) {
	// Insertion sort — messages are nearly sorted per-peer already.
	for i := 1; i < len(msgs); i++ {
		for j := i; j > 0 && msgs[j-1].Timestamp.After(msgs[j].Timestamp); j-- {
			msgs[j-1], msgs[j] = msgs[j], msgs[j-1]
		}
	}
}
