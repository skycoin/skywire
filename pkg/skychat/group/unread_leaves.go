// Package group pkg/skychat/group/unread_leaves.go c3-app-chat
package group

import (
	"bytes"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

// unreadLeavesCap bounds the messages kept for a key that may never come.
const unreadLeavesCap = 512

// unreadLeaf is a message no key of ours opens yet, with how it arrived.
type unreadLeaf struct {
	event  treestore.UpdateEvent
	ownToo bool
	source cipher.PubKey
}

// unreadLeaves holds messages that arrived before the key that opens them: the
// two travel in different feeds, so this order is normal after a rotation.
type unreadLeaves struct {
	mu     sync.Mutex
	leaves []unreadLeaf
}

// unreadLeafKeep keeps ev for the next key. It returns false for a copy of one
// that is kept already, whichever feed that came from.
func (s *Session) unreadLeafKeep(ev treestore.UpdateEvent, ownToo bool, source cipher.PubKey) bool {
	s.unread.mu.Lock()
	defer s.unread.mu.Unlock()
	for _, l := range s.unread.leaves {
		if l.event.Path == ev.Path && bytes.Equal(l.event.Value, ev.Value) {
			return false
		}
	}
	ev.Value = append([]byte(nil), ev.Value...)
	s.unread.leaves = append(s.unread.leaves, unreadLeaf{ev, ownToo, source})
	if over := len(s.unread.leaves) - unreadLeavesCap; over > 0 {
		s.unread.leaves = s.unread.leaves[over:]
	}
	return true
}

// unreadLeavesReplay reads the kept messages again. One that still does not open
// is kept again. Call it without membersMu, after a new key is in.
func (s *Session) unreadLeavesReplay() {
	s.unread.mu.Lock()
	leaves := s.unread.leaves
	s.unread.leaves = nil
	s.unread.mu.Unlock()
	for _, l := range leaves {
		s.applyUpdates([]treestore.UpdateEvent{l.event}, l.ownToo, l.source)
	}
}
