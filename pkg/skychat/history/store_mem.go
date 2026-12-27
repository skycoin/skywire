// Package history pkg/skychat/history/store_mem.go c3-app-chat
//
// MemStore keeps history in memory only, for a skychat run without
// --persist: the chat page reads its threads from the store, and the old
// page kept them in the browser instead. Nothing is written to disk and the
// history ends with the process.
package history

import (
	"sort"
	"sync"
	"time"
)

// MemStore is a Store held in memory. It keeps the size, whitelist and
// per-conversation caps of Limits. A rate limit guards a disk, so it does
// not apply here.
type MemStore struct {
	limits Limits
	mu     sync.Mutex
	peers  map[string][]Message
	groups map[string][]GroupMessage
	seen   map[string]bool
	bytes  int64
}

// NewMemStore returns an empty MemStore.
func NewMemStore(limits Limits) (*MemStore, error) {
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	return &MemStore{limits: limits, peers: map[string][]Message{}, groups: map[string][]GroupMessage{}, seen: map[string]bool{}}, nil
}

func (s *MemStore) admit(key, text string) error {
	if key == "" {
		return ErrEmptyPeer
	}
	if s.limits.MaxMessageSize > 0 && len(text) > s.limits.MaxMessageSize {
		return ErrTooLarge
	}
	if s.limits.WhitelistOnly && !s.limits.Whitelist[key] {
		return ErrNotWhitelisted
	}
	if s.limits.TotalCapBytes > 0 && s.bytes+int64(len(text)) > s.limits.TotalCapBytes {
		return ErrStorageFull
	}
	return nil
}

// Append implements Store.
func (s *MemStore) Append(msg Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.admit(msg.Peer, msg.Text); err != nil {
		return err
	}
	s.appendLocked(msg)
	return nil
}

func (s *MemStore) appendLocked(msg Message) int {
	list := append(s.peers[msg.Peer], msg)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Timestamp.Before(list[j].Timestamp) })
	s.bytes += int64(len(msg.Text))
	evicted := 0
	for s.limits.PerPeerCap > 0 && len(list) > s.limits.PerPeerCap {
		s.bytes -= int64(len(list[0].Text))
		list = list[1:]
		evicted++
	}
	s.peers[msg.Peer] = list
	return evicted
}

// MarkSeen implements Store.
func (s *MemStore) MarkSeen(peer, id string) (bool, error) {
	if peer == "" || id == "" {
		return false, ErrEmptyPeer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := peer + "\x00" + id
	before := s.seen[k]
	s.seen[k] = true
	return before, nil
}

// Seen implements Store.
func (s *MemStore) Seen(peer, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[peer+"\x00"+id], nil
}

// ListByPeer implements Store.
func (s *MemStore) ListByPeer(peer string, limit int) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tail(s.peers[peer], limit), nil
}

// ListRecent implements Store.
func (s *MemStore) ListRecent(limit int) ([]Message, error) {
	s.mu.Lock()
	var all []Message
	for _, list := range s.peers {
		all = append(all, list...)
	}
	s.mu.Unlock()
	sort.SliceStable(all, func(i, j int) bool { return all[i].Timestamp.Before(all[j].Timestamp) })
	return tail(all, limit), nil
}

// DeleteByID implements Store.
func (s *MemStore) DeleteByID(peer, id string) (bool, error) {
	if peer == "" {
		return false, ErrEmptyPeer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.peers[peer]
	for i := range list {
		if list[i].hasID(id) {
			s.bytes -= int64(len(list[i].Text))
			s.peers[peer] = append(list[:i:i], list[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

// DeletePeer implements Store.
func (s *MemStore) DeletePeer(peer string) (int, error) {
	if peer == "" {
		return 0, ErrEmptyPeer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.peers[peer])
	for _, m := range s.peers[peer] {
		s.bytes -= int64(len(m.Text))
	}
	delete(s.peers, peer)
	return n, nil
}

// Peers implements Store.
func (s *MemStore) Peers() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return keys(s.peers), nil
}

// AppendGroup implements Store.
func (s *MemStore) AppendGroup(msg GroupMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.admit(msg.GroupID, msg.Text); err != nil {
		return err
	}
	// A group message can arrive by more than one path, as in AppendGroup
	// of BoltStore.
	k := groupMessageKey(msg)
	for _, m := range s.groups[msg.GroupID] {
		if groupMessageKey(m) == k {
			return nil
		}
	}
	s.appendGroupLocked(msg)
	return nil
}

func (s *MemStore) appendGroupLocked(msg GroupMessage) int {
	list := append(s.groups[msg.GroupID], msg)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Timestamp.Before(list[j].Timestamp) })
	s.bytes += int64(len(msg.Text))
	evicted := 0
	for s.limits.PerPeerCap > 0 && len(list) > s.limits.PerPeerCap {
		s.bytes -= int64(len(list[0].Text))
		list = list[1:]
		evicted++
	}
	s.groups[msg.GroupID] = list
	return evicted
}

// ListByGroup implements Store.
func (s *MemStore) ListByGroup(groupID string, limit int) ([]GroupMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tail(s.groups[groupID], limit), nil
}

// ListGroupBefore implements Store.
func (s *MemStore) ListGroupBefore(groupID string, before time.Time, limit int) ([]GroupMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.groups[groupID]
	if !before.IsZero() {
		n := sort.Search(len(list), func(i int) bool { return !list[i].Timestamp.Before(before) })
		list = list[:n]
	}
	return tail(list, limit), nil
}

// ListGroupSince implements Store.
func (s *MemStore) ListGroupSince(groupID string, since time.Time) ([]GroupMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.groups[groupID]
	n := sort.Search(len(list), func(i int) bool { return list[i].Timestamp.After(since) })
	if n == len(list) {
		return nil, nil
	}
	return append([]GroupMessage(nil), list[n:]...), nil
}

// Groups implements Store.
func (s *MemStore) Groups() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return keys(s.groups), nil
}

// DeleteGroup implements Store.
func (s *MemStore) DeleteGroup(groupID string) (int, error) {
	if groupID == "" {
		return 0, ErrEmptyPeer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.groups[groupID])
	for _, m := range s.groups[groupID] {
		s.bytes -= int64(len(m.Text))
	}
	delete(s.groups, groupID)
	return n, nil
}

// DeleteGroupMessage implements Store.
func (s *MemStore) DeleteGroupMessage(groupID, senderPK string, ts time.Time, match func(text string) bool) (int, error) {
	if groupID == "" {
		return 0, ErrEmptyPeer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.groups[groupID][:0]
	n := 0
	for _, m := range s.groups[groupID] {
		if m.SenderPK == senderPK && m.Timestamp.Equal(ts) && match(m.Text) {
			s.bytes -= int64(len(m.Text))
			n++
			continue
		}
		kept = append(kept, m)
	}
	if len(s.groups[groupID]) > 0 {
		s.groups[groupID] = kept
	}
	return n, nil
}

// Import implements Store. Records already held are skipped.
func (s *MemStore) Import(msgs []Message, groups []GroupMessage) (ImportResult, error) {
	var res ImportResult
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff, expires := s.limits.expiryCutoff(time.Now().UTC())
	seen := map[string]bool{}
	for _, list := range s.peers {
		for _, m := range list {
			seen[m.Peer+"\x00"+messageKey(m)] = true
		}
	}
	for _, m := range msgs {
		k := m.Peer + "\x00" + messageKey(m)
		if seen[k] {
			res.Duplicates++
			continue
		}
		if s.admit(m.Peer, m.Text) != nil {
			res.Rejected++
			continue
		}
		seen[k] = true
		res.Evicted += s.appendLocked(m)
		res.Messages++
		if expires && m.Timestamp.Before(cutoff) {
			res.Expiring++
		}
	}
	for _, list := range s.groups {
		for _, m := range list {
			seen[m.GroupID+"\x00"+groupMessageKey(m)] = true
		}
	}
	for _, m := range groups {
		k := m.GroupID + "\x00" + groupMessageKey(m)
		if seen[k] {
			res.Duplicates++
			continue
		}
		if s.admit(m.GroupID, m.Text) != nil {
			res.Rejected++
			continue
		}
		seen[k] = true
		res.Evicted += s.appendGroupLocked(m)
		res.GroupMessages++
		if expires && m.Timestamp.Before(cutoff) {
			res.Expiring++
		}
	}
	return res, nil
}

// Close implements Store and drops the history.
func (s *MemStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peers, s.groups, s.bytes = map[string][]Message{}, map[string][]GroupMessage{}, 0
	return nil
}

func tail[T any](list []T, limit int) []T {
	if limit > 0 && len(list) > limit {
		list = list[len(list)-limit:]
	}
	return append([]T(nil), list...)
}

func keys[T any](m map[string][]T) []string {
	out := make([]string, 0, len(m))
	for k, list := range m {
		if len(list) > 0 {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

var _ Store = (*MemStore)(nil)
