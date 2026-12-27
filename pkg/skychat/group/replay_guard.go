// Package group pkg/skychat/group/replay_guard.go c3-app-chat
//
// Freshness gate for signed gossip. Signatures never expire, so a replayed leaf could undo a
// kick. Only a strictly newer IssuedAt per (family, target) applies.
package group

import (
	"maps"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Mutation families. One byte each, since they are only a prefix of a persisted key.
const (
	familyRoster = "r"
	familyAdmin  = "a"
	familyMod    = "m"
	// familyKey covers key rotations, ordered group-wide so that a replay cannot restore a key
	// that an evicted member still holds.
	familyKey = "k"
)

// groupScopeKey is the watermark target of group-wide mutations. It cannot collide with a PK
// hex string.
const groupScopeKey = "group"

// maxMutationSkew bounds how far ahead IssuedAt may be, or one future-dated leaf would
// freeze that target's state for good.
const maxMutationSkew = 5 * time.Minute

// watermarkKey builds the (family, target) map key. Group-wide mutations use groupScopeKey.
func watermarkKey(family string, pk cipher.PubKey) string {
	if pk == (cipher.PubKey{}) {
		return family + ":" + groupScopeKey
	}
	return family + ":" + pk.Hex()
}

// mutationFresh reports whether a mutation should apply, and why not. A zero IssuedAt is
// refused, since signers always set it.
func mutationFresh(seen map[string]time.Time, key string, issuedAt, now time.Time) (bool, string) {
	if issuedAt.IsZero() {
		return false, "mutation has no issue time"
	}
	if issuedAt.After(now.Add(maxMutationSkew)) {
		return false, "mutation is dated too far in the future"
	}
	last, ok := seen[key]
	if !ok {
		return true, ""
	}
	// Strictly newer, so the same leaf arriving again is dropped.
	if !issuedAt.After(last) {
		return false, "mutation is older than the last one applied for this target"
	}
	return true, ""
}

// recordMutation advances the watermark for key and never moves it back, even for the
// re-assertions that publish old timestamps.
func recordMutation(seen map[string]time.Time, key string, issuedAt time.Time) map[string]time.Time {
	if seen == nil {
		seen = make(map[string]time.Time, 1)
	}
	if cur, ok := seen[key]; ok && !issuedAt.After(cur) {
		return seen
	}
	seen[key] = issuedAt.UTC()
	return seen
}

// assertionTimeLocked dates a re-assertion by when the state was learned, else by group
// creation. Dating it now would undo other admins' evictions. Caller holds membersMu.
func (s *Session) assertionTimeLocked(family string, pk cipher.PubKey) time.Time {
	if at, ok := s.mutationSeen[watermarkKey(family, pk)]; ok && !at.IsZero() {
		return at
	}
	if !s.cfg.Record.CreatedAt.IsZero() {
		return s.cfg.Record.CreatedAt.UTC()
	}
	return time.Now().UTC()
}

// mergeWatermarks keeps the later timestamp of each key, because snapshots from several
// writers interleave and an overwrite could reopen a replay.
func mergeWatermarks(base, incoming map[string]time.Time) map[string]time.Time {
	if len(incoming) == 0 {
		return copyWatermarks(base)
	}
	out := copyWatermarks(base)
	if out == nil {
		out = make(map[string]time.Time, len(incoming))
	}
	for k, v := range incoming {
		if cur, ok := out[k]; !ok || v.After(cur) {
			out[k] = v.UTC()
		}
	}
	return out
}

// copyWatermarks returns an independent copy, or nil for an empty input
// so an untouched Record keeps marshaling without the field.
func copyWatermarks(in map[string]time.Time) map[string]time.Time {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]time.Time, len(in))
	maps.Copy(out, in)
	return out
}

// SetMutationSeenHandler installs the callback that persists watermarks. Without it a
// restart forgets them and reopens the replay window.
func (s *Session) SetMutationSeenHandler(f func(map[string]time.Time)) {
	s.membersMu.Lock()
	s.onMutationSeen = f
	s.membersMu.Unlock()
}

// noteLocalMutation advances and persists the watermark for our own mutation. It never comes
// back to us, so a replay of our old leaf would otherwise pass.
func (s *Session) noteLocalMutation(family string, peerPK cipher.PubKey, issuedAt time.Time) {
	key := watermarkKey(family, peerPK)
	s.membersMu.Lock()
	s.mutationSeen = recordMutation(s.mutationSeen, key, issuedAt)
	s.cfg.Record.MutationSeen = copyWatermarks(s.mutationSeen)
	snapshot := copyWatermarks(s.mutationSeen)
	s.membersMu.Unlock()
	s.persistWatermarks(snapshot)
}

// MutationSeen returns a copy of the live watermark set.
func (s *Session) MutationSeen() map[string]time.Time {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return copyWatermarks(s.mutationSeen)
}

// persistWatermarks hands a snapshot to the store. Call it WITHOUT membersMu held, to keep
// store I/O off the inbound leaf path.
func (s *Session) persistWatermarks(seen map[string]time.Time) {
	s.membersMu.RLock()
	f := s.onMutationSeen
	s.membersMu.RUnlock()
	if f != nil {
		f(seen)
	}
}

// Watermarks are NEVER pruned. Entries for PKs with no roster state, such as kicked members,
// are exactly what stops their replayed RosterOpAdd.
