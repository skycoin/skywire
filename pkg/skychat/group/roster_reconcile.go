// Package group pkg/skychat/group/roster_reconcile.go c3-app-chat
//
// Receive side of roster and admin gossip (skycoin/skywire#3426). A mutation applies ONLY if
// it is signature valid and from a CURRENT admin, or any member could forge the roster.
package group

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// rosterBroadcastDelay is the wait after opening a session before re-broadcasting the
// roster, so the publisher and dmsg can settle and the Puts land.
const rosterBroadcastDelay = 3 * time.Second

// subscribedPrefixes is the CXO path prefixes every group subscriber watches, kept in one
// place so all SetPrefixes call sites agree.
func subscribedPrefixes() []string {
	return []string{MessagePathPrefix, RosterPathPrefix, AdminPathPrefix, ModerationPathPrefix, KeyPathPrefix}
}

// isGossipPath reports whether a leaf is signed control gossip, which the inbox loop skips
// because the reconciler already consumed it.
func isGossipPath(path string) bool {
	return strings.HasPrefix(path, RosterPathPrefix+"/") ||
		strings.HasPrefix(path, AdminPathPrefix+"/") ||
		strings.HasPrefix(path, ModerationPathPrefix+"/") ||
		strings.HasPrefix(path, KeyPathPrefix+"/")
}

// SetRosterChangeHandler installs a callback for roster changes, used to persist them.
// With nil, state still converges but is not saved.
func (s *Session) SetRosterChangeHandler(f func(members, admins []cipher.PubKey)) {
	s.onRosterChange = f
}

// SetRemovedHandler installs a callback invoked when a removal of this visor
// applies, so the manager can end the membership instead of leaving it open.
func (s *Session) SetRemovedHandler(f func()) {
	s.onRemoved = f
}

func containsPK(list []cipher.PubKey, pk cipher.PubKey) bool {
	return slices.Contains(list, pk)
}

func removePK(list []cipher.PubKey, pk cipher.PubKey) []cipher.PubKey {
	out := make([]cipher.PubKey, 0, len(list))
	for _, x := range list {
		if x != pk {
			out = append(out, x)
		}
	}
	return out
}

// applyRosterLeaf authenticates and applies one roster/<seq> leaf, dropping it unless the
// issuer is a current admin. Idempotent.
func (s *Session) applyRosterLeaf(body []byte) {
	// Unseal first. A leaf sealed under a key we do not hold yet is parked, not dropped.
	body, ok := s.openOrPark(familyRoster, body)
	if !ok {
		return
	}
	var m RosterMutation
	if err := json.Unmarshal(body, &m); err != nil {
		return
	}
	if m.GroupID.String() != s.cfg.Record.ID {
		return
	}
	if err := VerifyRoster(m); err != nil {
		s.log.WithError(err).Debug("group: reconcile: rejecting roster mutation with bad signature")
		return
	}

	s.membersMu.Lock()
	// AUTHORITY GATE: only a current admin may mutate the roster. Without this
	// any member could forge roster/<seq> leaves and add/remove arbitrary PKs.
	if !s.cfg.Record.AdministeredBy(m.IssuerPK) {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).
			Debug("group: reconcile: rejecting roster mutation from non-admin issuer")
		return
	}
	// Freshness gate, since a signature stays valid forever and a replayed add would undo an
	// eviction. See replay_guard.go.
	wmKey := watermarkKey(familyRoster, m.PeerPK)
	if ok, why := mutationFresh(s.mutationSeen, wmKey, m.IssuedAt, time.Now().UTC()); !ok {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).WithField("peer", m.PeerPK.String()).
			WithField("reason", why).
			Debug("group: reconcile: rejecting stale roster mutation")
		return
	}
	s.mutationSeen = recordMutation(s.mutationSeen, wmKey, m.IssuedAt)
	s.cfg.Record.MutationSeen = copyWatermarks(s.mutationSeen)
	seenSnapshot := copyWatermarks(s.mutationSeen)
	changed := false
	removedMe := false
	switch m.Op {
	case RosterOpAdd:
		// A ban must hold even if the watermarks are lost, so never re-add a banned PK.
		if s.cfg.Record.Bans(m.PeerPK) {
			s.membersMu.Unlock()
			s.log.WithField("peer", m.PeerPK.String()).
				Warn("group: reconcile: refusing to add a banned peer")
			s.persistWatermarks(seenSnapshot)
			return
		}
		if m.PeerPK != (cipher.PubKey{}) && !containsPK(s.cfg.Record.Members, m.PeerPK) {
			s.cfg.Record.Members = append(s.cfg.Record.Members, m.PeerPK)
			changed = true
		}
	case RosterOpRemove:
		// Never let a remove strip the founder — matches DemoteAdmin's
		// founder-immutability and keeps the group recoverable.
		if m.PeerPK != s.cfg.Record.OwnerPK && containsPK(s.cfg.Record.Members, m.PeerPK) {
			s.cfg.Record.Members = removePK(s.cfg.Record.Members, m.PeerPK)
			changed = true
		}
		// A removal of this visor from before it last joined is history.
		removedMe = m.PeerPK == s.cfg.MyPK && m.PeerPK != s.cfg.Record.OwnerPK && m.IssuedAt.After(s.cfg.Record.JoinedAt)
	}
	members := append([]cipher.PubKey(nil), s.cfg.Record.Members...)
	admins := append([]cipher.PubKey(nil), s.cfg.Record.Admins...)
	s.membersMu.Unlock()

	// Persist even if nothing changed, since the watermark advanced and must survive a restart.
	s.persistWatermarks(seenSnapshot)

	if removedMe && s.onRemoved != nil {
		s.log.WithField("issuer", m.IssuerPK.String()).Info("group: reconcile: an admin removed this visor")
		s.onRemoved()
		return
	}
	if !changed {
		return
	}
	s.log.WithField("op", int(m.Op)).WithField("peer", m.PeerPK.String()).
		Debug("group: reconcile: applied roster mutation")
	// Reconcile peer subscriptions so this visor follows the new member where its role calls.
	if _, err := s.SetAllowlist(members); err != nil {
		s.log.WithError(err).Debug("group: reconcile: SetAllowlist after roster change failed")
	}
	// SetAllowlist changes no peer subs on a member session, so SetAdminRoster reapplies the
	// rule. Async because dialing an offline peer would stall the receive pump.
	go func() {
		if _, err := s.SetAdminRoster(admins); err != nil {
			s.log.WithError(err).Debug("group: reconcile: peer-sub re-evaluation after roster change failed")
		}
	}()
	if s.onRosterChange != nil {
		s.onRosterChange(members, admins)
	}
}

// applyAdminLeaf authenticates and applies one admin/<seq> promote or demote leaf. The
// founder can never be demoted.
func (s *Session) applyAdminLeaf(body []byte) {
	body, ok := s.openOrPark(familyAdmin, body)
	if !ok {
		return
	}
	var m AdminMutation
	if err := json.Unmarshal(body, &m); err != nil {
		return
	}
	if m.GroupID.String() != s.cfg.Record.ID {
		return
	}
	if err := VerifyAdmin(m); err != nil {
		s.log.WithError(err).Debug("group: reconcile: rejecting admin mutation with bad signature")
		return
	}

	s.membersMu.Lock()
	if !s.cfg.Record.AdministeredBy(m.IssuerPK) {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).
			Debug("group: reconcile: rejecting admin mutation from non-admin issuer")
		return
	}
	// Freshness gate — without it, a replayed AdminOpPromote re-grants
	// authority to an admin who was later demoted.
	wmKey := watermarkKey(familyAdmin, m.PeerPK)
	if ok, why := mutationFresh(s.mutationSeen, wmKey, m.IssuedAt, time.Now().UTC()); !ok {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).WithField("peer", m.PeerPK.String()).
			WithField("reason", why).
			Debug("group: reconcile: rejecting stale admin mutation")
		return
	}
	s.mutationSeen = recordMutation(s.mutationSeen, wmKey, m.IssuedAt)
	s.cfg.Record.MutationSeen = copyWatermarks(s.mutationSeen)
	seenSnapshot := copyWatermarks(s.mutationSeen)
	changed := false
	switch m.Op {
	case AdminOpPromote:
		if m.PeerPK != (cipher.PubKey{}) && !s.cfg.Record.AdministeredBy(m.PeerPK) {
			s.cfg.Record.Admins = append(s.cfg.Record.Admins, m.PeerPK)
			changed = true
		}
	case AdminOpDemote:
		if m.PeerPK != s.cfg.Record.OwnerPK && containsPK(s.cfg.Record.Admins, m.PeerPK) {
			s.cfg.Record.Admins = removePK(s.cfg.Record.Admins, m.PeerPK)
			changed = true
		}
	}
	s.cfg.Record.EnsureFounderInAdmins()
	members := append([]cipher.PubKey(nil), s.cfg.Record.Members...)
	admins := append([]cipher.PubKey(nil), s.cfg.Record.Admins...)
	s.membersMu.Unlock()

	s.persistWatermarks(seenSnapshot)

	if !changed {
		return
	}
	s.log.WithField("op", int(m.Op)).WithField("peer", m.PeerPK.String()).
		Debug("group: reconcile: applied admin mutation")
	// Admin-set changes shift who non-admins subscribe to (admins) and who
	// admins aggregate — reconcile both sides.
	if _, err := s.SetAdminRoster(admins); err != nil {
		s.log.WithError(err).Debug("group: reconcile: SetAdminRoster after admin change failed")
	}
	if _, err := s.SetAllowlist(members); err != nil {
		s.log.WithError(err).Debug("group: reconcile: SetAllowlist after admin change failed")
	}
	if s.onRosterChange != nil {
		s.onRosterChange(members, admins)
	}
}

// BroadcastRoster re-publishes members and admins so late joiners learn people added at
// create time. Admins only, idempotent on receive, and errors wait for the next open.
func (s *Session) BroadcastRoster() {
	// This runs after a delay, so the session may already be closed.
	if s == nil || s.pub == nil || s.closed.Load() {
		return
	}
	s.membersMu.RLock()
	self := s.cfg.MyPK
	owner := s.cfg.Record.OwnerPK
	if !s.cfg.Record.AdministeredBy(self) {
		s.membersMu.RUnlock()
		return
	}
	members := append([]cipher.PubKey(nil), s.cfg.Record.Members...)
	admins := append([]cipher.PubKey(nil), s.cfg.Record.Admins...)
	// Date re-assertions by when we learned them, or a restarting admin would outrank other
	// admins' evictions.
	memberAt := make(map[cipher.PubKey]time.Time, len(members))
	for _, pk := range members {
		memberAt[pk] = s.assertionTimeLocked(familyRoster, pk)
	}
	adminAt := make(map[cipher.PubKey]time.Time, len(admins))
	for _, pk := range admins {
		adminAt[pk] = s.assertionTimeLocked(familyAdmin, pk)
	}
	s.membersMu.RUnlock()

	for _, pk := range members {
		if pk == self {
			continue
		}
		if _, err := s.publishRosterMutationAt(RosterOpAdd, pk, 0, memberAt[pk], true); err != nil {
			s.log.WithError(err).WithField("peer", pk.String()).
				Debug("group: BroadcastRoster: roster add publish failed")
		}
	}
	for _, pk := range admins {
		if pk == self || pk == owner {
			continue // owner is an implicit admin; self needs no promotion
		}
		if _, err := s.publishAdminMutationAt(AdminOpPromote, pk, 0, adminAt[pk], true); err != nil {
			s.log.WithError(err).WithField("peer", pk.String()).
				Debug("group: BroadcastRoster: admin promote publish failed")
		}
	}
}
