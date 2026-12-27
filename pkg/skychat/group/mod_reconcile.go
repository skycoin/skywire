// Package group pkg/skychat/group/mod_reconcile.go c3-app-chat
//
// Emit, apply and enforce moderation state. A mutation counts only if it is signature valid
// and from a CURRENT admin, or any member could forge a ban.
package group

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// SetModChangeHandler installs a callback for each change to moderation state, used to
// persist it. With nil, state still converges but is not saved.
func (s *Session) SetModChangeHandler(f func(ModState)) {
	s.onModChange = f
}

// SetJoinRequestHandler installs the admission decision callback. The session authenticates
// the requester and the handler decides.
func (s *Session) SetJoinRequestHandler(h JoinRequestHandler) {
	s.membersMu.Lock()
	s.onJoinRequest = h
	s.membersMu.Unlock()
}

// ModState is a snapshot of a group's moderation state. The "since" times only mean
// something together with their flags, so it travels as one.
type ModState struct {
	Banned        []cipher.PubKey
	Muted         []cipher.PubKey
	MutedSince    map[string]time.Time
	ReadOnly      bool
	ReadOnlySince time.Time
	// PeerBackfillDisabled mirrors Record.PeerBackfillDisabled — a
	// group-wide admin toggle that converges through this same envelope.
	PeerBackfillDisabled bool
	// RemovedMessages mirrors Record.RemovedMessages.
	RemovedMessages []RemovedMessage
	// PinnedMessages mirrors Record.PinnedMessages.
	PinnedMessages []PinnedMessage
	// The permission fields mirror the Record fields of the same name.
	MemberPermissions    MemberPermissions
	MemberPermissionsSet bool
	SlowModeSec          uint32
	PermissionsSince     time.Time
}

// modStateOf builds a snapshot from a Record.
func modStateOf(r Record) ModState {
	return ModState{
		Banned:               append([]cipher.PubKey(nil), r.Banned...),
		Muted:                append([]cipher.PubKey(nil), r.Muted...),
		MutedSince:           copyMuteTimes(r.MutedSince),
		ReadOnly:             r.ReadOnly,
		ReadOnlySince:        r.ReadOnlySince,
		PeerBackfillDisabled: r.PeerBackfillDisabled,
		RemovedMessages:      append([]RemovedMessage(nil), r.RemovedMessages...),
		PinnedMessages:       append([]PinnedMessage(nil), r.PinnedMessages...),
		MemberPermissions:    r.MemberPermissions,
		MemberPermissionsSet: r.MemberPermissionsSet,
		SlowModeSec:          r.SlowModeSec,
		PermissionsSince:     r.PermissionsSince,
	}
}

// applyTo writes the snapshot onto a Record.
func (m ModState) applyTo(r *Record) {
	r.Banned = append([]cipher.PubKey(nil), m.Banned...)
	r.Muted = append([]cipher.PubKey(nil), m.Muted...)
	r.MutedSince = copyMuteTimes(m.MutedSince)
	r.ReadOnly = m.ReadOnly
	r.ReadOnlySince = m.ReadOnlySince
	r.PeerBackfillDisabled = m.PeerBackfillDisabled
	r.RemovedMessages = append([]RemovedMessage(nil), m.RemovedMessages...)
	r.PinnedMessages = append([]PinnedMessage(nil), m.PinnedMessages...)
	r.MemberPermissions = m.MemberPermissions
	r.MemberPermissionsSet = m.MemberPermissionsSet
	r.SlowModeSec = m.SlowModeSec
	r.PermissionsSince = m.PermissionsSince
}

// mergeNewer folds into m the pins and permissions of r that are newer
// than its own, so a snapshot read before a record landed cannot undo it.
func (m *ModState) mergeNewer(r Record) {
	m.RemovedMessages = removedMessagesUnion(m.RemovedMessages, r.RemovedMessages)
	m.PinnedMessages = pinsUnion(m.PinnedMessages, r.PinnedMessages, r.OwnerPK)
	if r.MemberPermissionsSet && (!m.MemberPermissionsSet || r.PermissionsSince.After(m.PermissionsSince)) {
		m.MemberPermissions = r.MemberPermissions
		m.MemberPermissionsSet = true
		m.SlowModeSec = r.SlowModeSec
		m.PermissionsSince = r.PermissionsSince
	}
}

func copyMuteTimes(in map[string]time.Time) map[string]time.Time {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]time.Time, len(in))
	maps.Copy(out, in)
	return out
}

// Moderation returns a snapshot of this session's live moderation state.
func (s *Session) Moderation() ModState {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return s.moderationLocked()
}

func (s *Session) moderationLocked() ModState {
	return ModState{
		Banned:        append([]cipher.PubKey(nil), s.banned...),
		Muted:         append([]cipher.PubKey(nil), s.muted...),
		MutedSince:    copyMuteTimes(s.mutedSince),
		ReadOnly:      s.readOnly,
		ReadOnlySince: s.readOnlySince,
		// The record is the live state here. It must be in the snapshot, or applyModLeaf would zero
		// it on the round trip and the toggle would revert.
		PeerBackfillDisabled: s.cfg.Record.PeerBackfillDisabled,
		RemovedMessages:      append([]RemovedMessage(nil), s.cfg.Record.RemovedMessages...),
		PinnedMessages:       append([]PinnedMessage(nil), s.cfg.Record.PinnedMessages...),
		MemberPermissions:    s.cfg.Record.MemberPermissions,
		MemberPermissionsSet: s.cfg.Record.MemberPermissionsSet,
		SlowModeSec:          s.cfg.Record.SlowModeSec,
		PermissionsSince:     s.cfg.Record.PermissionsSince,
	}
}

// SetModeration replaces the live state and returns newly banned PKs for teardown. The owner
// must then call SetAllowlist, since a banned PK must lose its CXO seat.
func (s *Session) SetModeration(st ModState) []cipher.PubKey {
	s.membersMu.Lock()
	prev := make(map[cipher.PubKey]bool, len(s.banned))
	for _, pk := range s.banned {
		prev[pk] = true
	}
	var newlyBanned []cipher.PubKey
	for _, pk := range st.Banned {
		if !prev[pk] {
			newlyBanned = append(newlyBanned, pk)
		}
	}
	s.banned = append([]cipher.PubKey(nil), st.Banned...)
	s.muted = append([]cipher.PubKey(nil), st.Muted...)
	s.mutedSince = copyMuteTimes(st.MutedSince)
	s.readOnly = st.ReadOnly
	s.readOnlySince = st.ReadOnlySince
	// A snapshot read before a removal, pin or permissions record landed
	// must not drop it.
	st.mergeNewer(s.cfg.Record)
	st.applyTo(&s.cfg.Record)
	s.membersMu.Unlock()
	return newlyBanned
}

// isBannedLocked / isMutedLocked assume membersMu is held.
func (s *Session) isBannedLocked(pk cipher.PubKey) bool { return containsPK(s.banned, pk) }
func (s *Session) isMutedLocked(pk cipher.PubKey) bool  { return containsPK(s.muted, pk) }

// Bans reports whether pk is barred from this group.
func (s *Session) Bans(pk cipher.PubKey) bool {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return s.isBannedLocked(pk)
}

// senderAllowedToPost is the reader gate. Mute and read-only apply only forward, bans and
// the channel rule to any age. Admins skip read-only but not mute.
func (s *Session) senderAllowedToPost(senderPK cipher.PubKey, ts time.Time) (bool, string) {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	switch {
	case s.isBannedLocked(senderPK):
		return false, "banned"
	case s.isMutedLocked(senderPK) && afterOrEqual(ts, s.mutedSince[senderPK.Hex()]):
		return false, "muted"
	case s.cfg.Record.Channel() && !s.cfg.Record.AdministeredBy(senderPK):
		return false, "channel is admins-only"
	case s.readOnly && !s.cfg.Record.AdministeredBy(senderPK) && afterOrEqual(ts, s.readOnlySince):
		return false, "group is read-only"
	default:
		return true, ""
	}
}

// afterOrEqual reports whether ts falls in a restriction begun at since. A zero since or a
// zero ts counts as covered, so an undated message cannot slip past.
func afterOrEqual(ts, since time.Time) bool {
	if since.IsZero() || ts.IsZero() {
		return true
	}
	return !ts.Before(since)
}

// ErrPostNotPermitted is returned by Send when moderation forbids posting. It is wrapped
// with a reason the UI can show verbatim.
var ErrPostNotPermitted = errors.New("group: posting not permitted")

// CanPostLocally reports whether this visor may post, and why not, so a muted operator gets
// an error instead of publishing messages that every reader drops.
func (s *Session) CanPostLocally() (bool, string) {
	return s.senderAllowedToPost(s.cfg.MyPK, time.Now().UTC())
}

// PublishModMutation writes a signed moderation mutation to this session's feed.
// Peer-scoped ops take peerPK, and group-scoped ops must pass the zero value.
func (s *Session) PublishModMutation(op ModOp, peerPK cipher.PubKey, parentSeq uint64) (uint64, error) {
	return s.publishModMutationAt(op, peerPK, parentSeq, time.Now().UTC(), false)
}

// publishModMutationAt is PublishModMutation with an explicit issue
// time, for the re-assertion path (BroadcastModeration).
func (s *Session) publishModMutationAt(op ModOp, peerPK cipher.PubKey, parentSeq uint64, at time.Time, repeat bool) (uint64, error) {
	if s == nil || s.pub == nil {
		return 0, errors.New("group: PublishModMutation: no live publisher")
	}
	gid, err := uuid.Parse(s.cfg.Record.ID)
	if err != nil {
		return 0, fmt.Errorf("group: PublishModMutation: group id %q: %w", s.cfg.Record.ID, err)
	}
	m := ModerationMutation{
		GroupID:   gid,
		Op:        op,
		PeerPK:    peerPK,
		ParentSeq: parentSeq,
		IssuedAt:  at.UTC(),
	}
	if err := SignMod(&m, s.cfg.MySK); err != nil {
		return 0, fmt.Errorf("group: PublishModMutation: sign: %w", err)
	}
	body, err := MarshalMod(m)
	if err != nil {
		return 0, fmt.Errorf("group: PublishModMutation: marshal: %w", err)
	}
	// This leaf says who was banned or muted, so it is sealed under the group key.
	if body, err = s.sealGossipBody(body); err != nil {
		return 0, fmt.Errorf("group: PublishModMutation: seal: %w", err)
	}
	path, seq := s.modSeq.next(ModerationPathPrefix, repeat)
	if err := s.pub.Put(path, body); err != nil {
		return 0, fmt.Errorf("group: PublishModMutation: Put %s: %w", path, err)
	}
	s.noteLocalMutation(familyMod, peerPK, m.IssuedAt)
	return seq, nil
}

// applyModLeaf authenticates and applies one mod/<seq> leaf, dropping it unless the issuer
// is an admin. A ban or mute of the founder is refused.
func (s *Session) applyModLeaf(body []byte) {
	s.modLeafApply(body)
}

// modLeafApply is applyModLeaf reporting whether the leaf changed state.
func (s *Session) modLeafApply(body []byte) bool {
	body, ok := s.openOrPark(familyMod, body)
	if !ok {
		return false
	}
	var m ModerationMutation
	if err := json.Unmarshal(body, &m); err != nil {
		return false
	}
	if m.GroupID.String() != s.cfg.Record.ID {
		return false
	}
	if err := VerifyMod(m); err != nil {
		s.log.WithError(err).Debug("group: reconcile: rejecting moderation mutation with bad signature")
		return false
	}

	s.membersMu.Lock()
	// Pins and renames may come from members the group lets do so, and
	// carry their own ordering, so they skip the admin gate and watermark.
	switch m.Op {
	case ModOpMessagePin, ModOpMessageUnpin, ModOpGroupInfo:
		changed := false
		if time.Until(m.IssuedAt) <= maxMutationSkew {
			if m.Op == ModOpGroupInfo {
				changed = s.groupInfoApplyLocked(m)
			} else {
				changed = s.pinApplyLocked(m)
			}
		}
		st := s.moderationLocked()
		name, nameAt := s.cfg.Record.Name, s.cfg.Record.NameSetAt
		s.membersMu.Unlock()
		if changed && m.Op == ModOpGroupInfo && s.onInfoChange != nil {
			s.onInfoChange(name, nameAt)
		}
		if changed && m.Op != ModOpGroupInfo && s.onModChange != nil {
			s.onModChange(st)
		}
		return changed
	}
	if !s.cfg.Record.AdministeredBy(m.IssuerPK) {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).
			Debug("group: reconcile: rejecting moderation mutation from non-admin issuer")
		return false
	}
	founderTarget := m.PeerPK == s.cfg.Record.OwnerPK
	if founderTarget && (m.Op == ModOpBan || m.Op == ModOpMute ||
		(m.Op == ModOpMessageRemove && m.IssuerPK != s.cfg.Record.OwnerPK)) {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).
			Warn("group: reconcile: refusing moderation mutation against founder")
		return false
	}
	// A removal cannot be undone, so it needs no freshness gate. It stays off the watermark so
	// it cannot outrank a later ban or unmute.
	if m.Op == ModOpMessageRemove {
		if time.Until(m.IssuedAt) > maxMutationSkew {
			s.membersMu.Unlock()
			return false
		}
		rm, changed := s.messageRemoveRecordLocked(m)
		st := s.moderationLocked()
		s.membersMu.Unlock()
		if changed {
			s.messageRemoveEnforce(rm, st)
		}
		return changed
	}
	// The permissions record carries the whole state and its own IssuedAt
	// ordering, so it stays off the group-scope watermark too.
	if m.Op == ModOpPermissions {
		changed := time.Until(m.IssuedAt) <= maxMutationSkew && s.permissionsApplyLocked(m)
		st := s.moderationLocked()
		s.membersMu.Unlock()
		if changed && s.onModChange != nil {
			s.onModChange(st)
		}
		return changed
	}
	// Freshness gate, so a replayed unban or unmute cannot lift a restriction. One watermark per
	// target covers all moderation ops, so the newest admin decision wins.
	wmKey := watermarkKey(familyMod, m.PeerPK)
	if ok, why := mutationFresh(s.mutationSeen, wmKey, m.IssuedAt, time.Now().UTC()); !ok {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).WithField("peer", m.PeerPK.String()).
			WithField("reason", why).WithField("op", int(m.Op)).
			Debug("group: reconcile: rejecting stale moderation mutation")
		return false
	}
	s.mutationSeen = recordMutation(s.mutationSeen, wmKey, m.IssuedAt)
	s.cfg.Record.MutationSeen = copyWatermarks(s.mutationSeen)
	seenSnapshot := copyWatermarks(s.mutationSeen)

	changed := false
	// Peer backfill changes who we subscribe to, so subscriptions are redone after unlocking.
	topologyChanged := false
	switch m.Op {
	case ModOpBan:
		if !containsPK(s.banned, m.PeerPK) {
			s.banned = append(s.banned, m.PeerPK)
			changed = true
		}
		// A banned PK left in Members would keep its allowlist seat.
		if containsPK(s.cfg.Record.Members, m.PeerPK) {
			s.cfg.Record.Members = removePK(s.cfg.Record.Members, m.PeerPK)
			changed = true
		}
		// A banned PK must lose admin, or its own mutations would still pass the authority gate.
		if containsPK(s.cfg.Record.Admins, m.PeerPK) {
			s.cfg.Record.Admins = removePK(s.cfg.Record.Admins, m.PeerPK)
			changed = true
		}
	case ModOpUnban:
		if containsPK(s.banned, m.PeerPK) {
			s.banned = removePK(s.banned, m.PeerPK)
			changed = true
		}
		// Unban does not re-add to Members. Re-entry goes through a join request.
	case ModOpMute:
		if !containsPK(s.muted, m.PeerPK) {
			s.muted = append(s.muted, m.PeerPK)
			// Use the issuer's time so every visor agrees on the mute cutoff.
			if s.mutedSince == nil {
				s.mutedSince = make(map[string]time.Time, 1)
			}
			s.mutedSince[m.PeerPK.Hex()] = m.IssuedAt.UTC()
			changed = true
		}
	case ModOpUnmute:
		if containsPK(s.muted, m.PeerPK) {
			s.muted = removePK(s.muted, m.PeerPK)
			delete(s.mutedSince, m.PeerPK.Hex())
			changed = true
		}
	case ModOpReadOnly:
		if !s.readOnly {
			s.readOnly = true
			s.readOnlySince = m.IssuedAt.UTC()
			changed = true
		}
	case ModOpReadWrite:
		if s.readOnly {
			s.readOnly = false
			s.readOnlySince = time.Time{}
			changed = true
		}
	case ModOpPeerBackfillOn:
		if s.cfg.Record.PeerBackfillDisabled {
			s.cfg.Record.PeerBackfillDisabled = false
			changed = true
			topologyChanged = true
		}
	case ModOpPeerBackfillOff:
		if !s.cfg.Record.PeerBackfillDisabled {
			s.cfg.Record.PeerBackfillDisabled = true
			changed = true
			topologyChanged = true
		}
	}

	s.moderationLocked().applyTo(&s.cfg.Record)
	s.cfg.Record.EnsureFounderInAdmins()
	modSnapshot := s.moderationLocked()
	members := append([]cipher.PubKey(nil), s.cfg.Record.Members...)
	admins := append([]cipher.PubKey(nil), s.cfg.Record.Admins...)
	wasBan := m.Op == ModOpBan
	s.membersMu.Unlock()

	s.persistWatermarks(seenSnapshot)

	if !changed {
		return false
	}
	s.log.WithField("op", int(m.Op)).WithField("peer", m.PeerPK.String()).
		Debug("group: reconcile: applied moderation mutation")

	// A ban shrank the roster, so reconcile to drop the allowlist seat and the peer sub.
	if wasBan {
		if _, err := s.SetAllowlist(members); err != nil {
			s.log.WithError(err).Debug("group: reconcile: SetAllowlist after ban failed")
		}
		if _, err := s.SetAdminRoster(admins); err != nil {
			s.log.WithError(err).Debug("group: reconcile: SetAdminRoster after ban failed")
		}
		if s.onRosterChange != nil {
			s.onRosterChange(members, admins)
		}
	}
	// Re-run the subscription rule, or the backfill toggle does nothing until restart.
	if topologyChanged {
		// Off the callback goroutine, because each peer dial can take 15s and would stall the whole
		// receive pump.
		go func() {
			if _, err := s.SetAdminRoster(admins); err != nil {
				s.log.WithError(err).Debug("group: reconcile: peer-sub re-evaluation after backfill toggle failed")
			}
		}()
	}
	if s.onModChange != nil {
		s.onModChange(modSnapshot)
	}
	return true
}

// BroadcastModeration re-publishes the moderation state on this feed for late joiners.
// It is a no-op for non-admins and idempotent on receive.
func (s *Session) BroadcastModeration() {
	if s == nil || s.pub == nil || s.closed.Load() {
		return
	}
	s.membersMu.RLock()
	if !s.cfg.Record.AdministeredBy(s.cfg.MyPK) {
		s.membersMu.RUnlock()
		return
	}
	st := s.moderationLocked()
	// Historical timestamps, same reason as BroadcastRoster: an echo of
	// an old decision must not out-rank another admin's newer one.
	modAt := make(map[cipher.PubKey]time.Time, len(st.Banned)+len(st.Muted))
	for _, pk := range st.Banned {
		modAt[pk] = s.assertionTimeLocked(familyMod, pk)
	}
	for _, pk := range st.Muted {
		modAt[pk] = s.assertionTimeLocked(familyMod, pk)
	}
	groupAt := s.assertionTimeLocked(familyMod, cipher.PubKey{})
	s.membersMu.RUnlock()

	for _, pk := range st.Banned {
		if _, err := s.publishModMutationAt(ModOpBan, pk, 0, modAt[pk], true); err != nil {
			s.log.WithError(err).WithField("peer", pk.String()).
				Debug("group: BroadcastModeration: ban publish failed")
		}
	}
	for _, pk := range st.Muted {
		if _, err := s.publishModMutationAt(ModOpMute, pk, 0, modAt[pk], true); err != nil {
			s.log.WithError(err).WithField("peer", pk.String()).
				Debug("group: BroadcastModeration: mute publish failed")
		}
	}
	// Emit read-only only when ON. Sending ReadWrite on resume could race another admin's
	// ReadOnly and reopen the room.
	if st.ReadOnly {
		if _, err := s.publishModMutationAt(ModOpReadOnly, cipher.PubKey{}, 0, groupAt, true); err != nil {
			s.log.WithError(err).Debug("group: BroadcastModeration: read-only publish failed")
		}
	}
	// Likewise only "off" is sent, so a resume cannot race another admin's "off".
	if st.PeerBackfillDisabled {
		if _, err := s.publishModMutationAt(ModOpPeerBackfillOff, cipher.PubKey{}, 0, groupAt, true); err != nil {
			s.log.WithError(err).Debug("group: BroadcastModeration: peer-backfill publish failed")
		}
	}
	s.removalsBroadcast(st.RemovedMessages)
	s.pinsBroadcast(st.PinnedMessages)
	if _, ok := s.pub.Get(permissionsPath); !ok && st.MemberPermissionsSet {
		if err := s.publishPermissionsAt(st.MemberPermissions, st.SlowModeSec, st.PermissionsSince, false); err != nil {
			s.log.WithError(err).Debug("group: BroadcastModeration: permissions publish failed")
		}
	}
}
