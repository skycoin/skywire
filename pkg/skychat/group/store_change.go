// Package group pkg/skychat/group/store_change.go c3-app-chat
package group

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
