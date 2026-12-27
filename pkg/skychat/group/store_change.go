// Package group pkg/skychat/group/store_change.go c3-app-chat
package group

import "time"

// change applies fn to the stored record and returns the result. Reading and
// writing happen under one lock, so a change made meanwhile is kept.
func (s *Store) change(id string, fn func(*Record)) (Record, error) {
	var out Record
	err := s.update(id, func(r *Record) {
		fn(r)
		out = *r
	})
	return out, err
}

// MarkMessage moves LastMessageAt forward to ts. An older ts writes nothing, since a
// feed that replays its history marks every message in it.
func (s *Store) MarkMessage(id string, ts time.Time) error {
	if now := time.Now(); ts.After(now) {
		ts = now // a sender's fast clock must not hold the time back later
	}
	if r, ok, err := s.Get(id); err == nil && ok && !ts.After(r.LastMessageAt) {
		return nil
	}
	return s.update(id, func(r *Record) {
		if ts.After(r.LastMessageAt) {
			r.LastMessageAt = ts
		}
	})
}
