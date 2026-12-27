// Package group pkg/skychat/group/roster_authority_test.go c3-app-chat
//
// Tests what SetAllowlist and SetAdminRoster (#2685) do to per-peer subscriptions, on an
// in-memory CXO publisher where connects fail instantly.
package group

import (
	"cmp"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/logging"
)

// newRosterSession builds a Session on an in-memory publisher with the
// per-peer maps initialized, ready for SetAllowlist / SetAdminRoster.
func newRosterSession(t *testing.T, myPK cipher.PubKey, mySK cipher.SecKey, rec Record) *Session {
	t.Helper()
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	return &Session{
		// PeerFanout -1 turns off the backfill ring so only the admin-roster rule is tested.
		cfg: Config{MyPK: myPK, MySK: mySK, Record: rec, PeerFanout: -1},
		pub: newInProcessPublisher(t, mySK),
		log: logging.MustGetLogger("group.roster-authority-test"),

		peerSubs:          map[cipher.PubKey]*treestore.Subscriber{},
		peerLastInboundNs: map[cipher.PubKey]*atomic.Int64{},
		peerUpdateCount:   map[cipher.PubKey]*atomic.Uint64{},
	}
}

// peerSubPKs returns the session's current per-peer subscription keys, sorted
// for comparison.
func peerSubPKs(s *Session) []cipher.PubKey {
	s.peerSubsMu.RLock()
	defer s.peerSubsMu.RUnlock()
	out := make([]cipher.PubKey, 0, len(s.peerSubs))
	for pk := range s.peerSubs {
		out = append(out, pk)
	}
	sortPKs(out)
	return out
}

func sortPKs(pks []cipher.PubKey) {
	slices.SortFunc(pks, func(a, b cipher.PubKey) int {
		return cmp.Compare(a.Hex(), b.Hex())
	})
}

// assertPKSet compares two PK sets order-insensitively.
func assertPKSet(t *testing.T, what string, got, want []cipher.PubKey) {
	t.Helper()
	g := append([]cipher.PubKey(nil), got...)
	w := append([]cipher.PubKey(nil), want...)
	sortPKs(g)
	sortPKs(w)
	if len(g) != len(w) {
		t.Errorf("%s = %v (%d), want %v (%d)", what, hexes(g), len(g), hexes(w), len(w))
		return
	}
	for i := range g {
		if g[i] != w[i] {
			t.Errorf("%s = %v, want %v", what, hexes(g), hexes(w))
			return
		}
	}
}

func hexes(pks []cipher.PubKey) []string {
	out := make([]string, len(pks))
	for i, pk := range pks {
		out[i] = pk.Hex()[:8]
	}
	return out
}

// assertBookkeepingMatchesSubs checks that the two per-peer counters track peerSubs exactly,
// or the staleness detector sees peers that no longer exist.
func assertBookkeepingMatchesSubs(t *testing.T, s *Session) {
	t.Helper()
	s.peerSubsMu.RLock()
	defer s.peerSubsMu.RUnlock()
	for pk := range s.peerSubs {
		if s.peerLastInboundNs[pk] == nil {
			t.Errorf("peer %s has a sub but no peerLastInboundNs entry", pk.Hex()[:8])
		}
		if s.peerUpdateCount[pk] == nil {
			t.Errorf("peer %s has a sub but no peerUpdateCount entry", pk.Hex()[:8])
		}
	}
	if len(s.peerLastInboundNs) != len(s.peerSubs) {
		t.Errorf("peerLastInboundNs has %d entries, want %d (one per sub) — evictions leaked",
			len(s.peerLastInboundNs), len(s.peerSubs))
	}
	if len(s.peerUpdateCount) != len(s.peerSubs) {
		t.Errorf("peerUpdateCount has %d entries, want %d (one per sub) — evictions leaked",
			len(s.peerUpdateCount), len(s.peerSubs))
	}
}

// --- SetAllowlist -----------------------------------------------------------

// TestSetAllowlist_MemberRefreshesAllowlistButNotPeerSubs checks that a member session
// updates who may follow its feed but evicts no peer subs.
func TestSetAllowlist_MemberRefreshesAllowlistButNotPeerSubs(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	late, _ := cipher.GenerateKeyPair()
	s := newRosterSession(t, me, sk, Record{OwnerPK: other, Role: RoleMember})

	evicted, err := s.SetAllowlist([]cipher.PubKey{me, other, late})
	if err != nil {
		t.Fatalf("SetAllowlist on a member session: %v", err)
	}
	if evicted != nil {
		t.Errorf("evicted = %v, want nil — members don't run the owner's peer-sub rule", hexes(evicted))
	}
	// The relay gate's view of membership tracked the change.
	if !s.isMember(late) {
		t.Error("a member added after Open is still missing from the live member set")
	}
	// And no peer subs were opened by this call.
	if got := peerSubPKs(s); len(got) != 0 {
		t.Errorf("peerSubs = %v, want none from a member-role SetAllowlist", hexes(got))
	}
}

func TestSetAllowlist_RejectsNilPublisher(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	s := &Session{cfg: Config{MyPK: me, MySK: sk, Record: Record{OwnerPK: me, Role: RoleOwner}}}

	if _, err := s.SetAllowlist([]cipher.PubKey{me}); err == nil {
		t.Fatal("a session with no publisher cannot set an allowlist; want an error")
	}
}

func TestSetAllowlist_AddsPeerSubsExcludingSelf(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	s := newRosterSession(t, me, sk, Record{OwnerPK: me, Role: RoleOwner})

	evicted, err := s.SetAllowlist([]cipher.PubKey{me, a, b})
	if err != nil {
		t.Fatalf("SetAllowlist: %v", err)
	}
	if len(evicted) != 0 {
		t.Errorf("evicted = %v, want none on a first allowlist", hexes(evicted))
	}
	// Self is excluded — a visor does not subscribe to its own feed.
	assertPKSet(t, "peerSubs", peerSubPKs(s), []cipher.PubKey{a, b})
	assertBookkeepingMatchesSubs(t, s)

	// The members snapshot keeps the full list, self included.
	s.membersMu.RLock()
	got := append([]cipher.PubKey(nil), s.members...)
	s.membersMu.RUnlock()
	assertPKSet(t, "members snapshot", got, []cipher.PubKey{me, a, b})
}

func TestSetAllowlist_EvictsRemovedMembers(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	s := newRosterSession(t, me, sk, Record{OwnerPK: me, Role: RoleOwner})

	if _, err := s.SetAllowlist([]cipher.PubKey{me, a, b}); err != nil {
		t.Fatalf("seed SetAllowlist: %v", err)
	}

	// Remove b.
	evicted, err := s.SetAllowlist([]cipher.PubKey{me, a})
	if err != nil {
		t.Fatalf("SetAllowlist: %v", err)
	}
	assertPKSet(t, "evicted", evicted, []cipher.PubKey{b})
	assertPKSet(t, "peerSubs", peerSubPKs(s), []cipher.PubKey{a})
	assertBookkeepingMatchesSubs(t, s)
}

func TestSetAllowlist_EmptyListEvictsEveryone(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	s := newRosterSession(t, me, sk, Record{OwnerPK: me, Role: RoleOwner})

	if _, err := s.SetAllowlist([]cipher.PubKey{me, a, b}); err != nil {
		t.Fatalf("seed SetAllowlist: %v", err)
	}
	evicted, err := s.SetAllowlist(nil)
	if err != nil {
		t.Fatalf("SetAllowlist(nil): %v", err)
	}
	assertPKSet(t, "evicted", evicted, []cipher.PubKey{a, b})
	if got := peerSubPKs(s); len(got) != 0 {
		t.Errorf("peerSubs = %v, want empty", hexes(got))
	}
	assertBookkeepingMatchesSubs(t, s)
}

// TestSetAllowlist_ReusesExistingSubs checks that reapplying a roster keeps live
// subscriptions and their connections.
func TestSetAllowlist_ReusesExistingSubs(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	a, _ := cipher.GenerateKeyPair()
	s := newRosterSession(t, me, sk, Record{OwnerPK: me, Role: RoleOwner})

	if _, err := s.SetAllowlist([]cipher.PubKey{me, a}); err != nil {
		t.Fatalf("seed SetAllowlist: %v", err)
	}
	s.peerSubsMu.RLock()
	first := s.peerSubs[a]
	s.peerSubsMu.RUnlock()
	if first == nil {
		t.Fatal("precondition: expected a sub for a")
	}

	evicted, err := s.SetAllowlist([]cipher.PubKey{me, a})
	if err != nil {
		t.Fatalf("SetAllowlist: %v", err)
	}
	if len(evicted) != 0 {
		t.Errorf("evicted = %v, want none — the roster did not change", hexes(evicted))
	}
	s.peerSubsMu.RLock()
	second := s.peerSubs[a]
	s.peerSubsMu.RUnlock()
	if first != second {
		t.Error("re-applying an unchanged roster replaced a live subscriber")
	}
}

// TestSetAllowlist_SnapshotsCallerSlice checks that session state does not alias the
// caller's slice, which would reshape the roster without the gate.
func TestSetAllowlist_SnapshotsCallerSlice(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	s := newRosterSession(t, me, sk, Record{OwnerPK: me, Role: RoleOwner})

	members := []cipher.PubKey{me, a}
	if _, err := s.SetAllowlist(members); err != nil {
		t.Fatalf("SetAllowlist: %v", err)
	}
	members[1] = b // caller mutates their slice afterwards

	s.membersMu.RLock()
	got := append([]cipher.PubKey(nil), s.members...)
	s.membersMu.RUnlock()
	assertPKSet(t, "members after the caller mutated its slice", got, []cipher.PubKey{me, a})
}

// TestSetAllowlist_EvictionKeepsTheSharedNodeAlive checks that closing an evicted peer's
// subscriber leaves the publisher's shared CXO node up.
func TestSetAllowlist_EvictionKeepsTheSharedNodeAlive(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	a, _ := cipher.GenerateKeyPair()
	s := newRosterSession(t, me, sk, Record{OwnerPK: me, Role: RoleOwner})

	if _, err := s.SetAllowlist([]cipher.PubKey{me, a}); err != nil {
		t.Fatalf("seed SetAllowlist: %v", err)
	}
	if _, err := s.SetAllowlist([]cipher.PubKey{me}); err != nil {
		t.Fatalf("evicting SetAllowlist: %v", err)
	}

	// The node still serves: a fresh subscriber can be created on it.
	other, _ := cipher.GenerateKeyPair()
	sub, err := treestore.NewSubscriberOnNode(s.pub.Node(), other, treestore.SubConfig{Logger: s.log})
	if err != nil {
		t.Fatalf("the shared CXO node did not survive an eviction: %v", err)
	}
	_ = sub.Close() //nolint:errcheck
}

// --- SetAdminRoster ---------------------------------------------------------

func TestSetAdminRoster_RejectsNilSessionOrPublisher(t *testing.T) {
	var nilSession *Session
	if _, err := nilSession.SetAdminRoster(nil); err == nil {
		t.Error("a nil session must return an error, not panic")
	}

	me, sk := cipher.GenerateKeyPair()
	s := &Session{cfg: Config{MyPK: me, MySK: sk, Record: Record{OwnerPK: me}}}
	if _, err := s.SetAdminRoster(nil); err == nil {
		t.Error("a session with no publisher must return an error")
	}
}

// TestSetAdminRoster_AdminFollowsEveryMember — an admin is an aggregator: it
// subscribes to every other member's feed so it can republish.
func TestSetAdminRoster_AdminFollowsEveryMember(t *testing.T) {
	me, sk := cipher.GenerateKeyPair() // me == an admin, not the founder
	owner, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	m, _ := cipher.GenerateKeyPair()

	s := newRosterSession(t, me, sk, Record{
		OwnerPK: owner,
		Role:    RoleMember,
		Members: []cipher.PubKey{owner, me, b, m},
	})

	evicted, err := s.SetAdminRoster([]cipher.PubKey{me})
	if err != nil {
		t.Fatalf("SetAdminRoster: %v", err)
	}
	if len(evicted) != 0 {
		t.Errorf("evicted = %v, want none", hexes(evicted))
	}
	assertPKSet(t, "peerSubs for an admin", peerSubPKs(s), []cipher.PubKey{owner, b, m})
	assertBookkeepingMatchesSubs(t, s)
}

// TestSetAdminRoster_NonAdminFollowsOnlyAdmins checks that a member follows only admin
// feeds, the founder included.
func TestSetAdminRoster_NonAdminFollowsOnlyAdmins(t *testing.T) {
	me, sk := cipher.GenerateKeyPair() // plain member
	owner, _ := cipher.GenerateKeyPair()
	adminA, _ := cipher.GenerateKeyPair()
	plainB, _ := cipher.GenerateKeyPair()

	s := newRosterSession(t, me, sk, Record{
		OwnerPK: owner,
		Role:    RoleMember,
		Members: []cipher.PubKey{owner, adminA, plainB, me},
	})

	if _, err := s.SetAdminRoster([]cipher.PubKey{adminA}); err != nil {
		t.Fatalf("SetAdminRoster: %v", err)
	}
	// owner is implicitly an admin (founder); plainB is not.
	assertPKSet(t, "peerSubs for a non-admin", peerSubPKs(s), []cipher.PubKey{owner, adminA})
	assertBookkeepingMatchesSubs(t, s)
}

// TestSetAdminRoster_DemotionEvictsTheDemotedAdminsSub checks that a visor stops following a
// peer that lost admin status.
func TestSetAdminRoster_DemotionEvictsTheDemotedAdminsSub(t *testing.T) {
	me, sk := cipher.GenerateKeyPair() // plain member
	owner, _ := cipher.GenerateKeyPair()
	adminA, _ := cipher.GenerateKeyPair()
	plainB, _ := cipher.GenerateKeyPair()

	s := newRosterSession(t, me, sk, Record{
		OwnerPK: owner,
		Role:    RoleMember,
		Members: []cipher.PubKey{owner, adminA, plainB, me},
	})

	if _, err := s.SetAdminRoster([]cipher.PubKey{adminA}); err != nil {
		t.Fatalf("seed SetAdminRoster: %v", err)
	}
	assertPKSet(t, "peerSubs before demotion", peerSubPKs(s), []cipher.PubKey{owner, adminA})

	// Demote adminA. The founder stays an admin via AdministeredBy's union.
	evicted, err := s.SetAdminRoster(nil)
	if err != nil {
		t.Fatalf("demoting SetAdminRoster: %v", err)
	}
	assertPKSet(t, "evicted on demotion", evicted, []cipher.PubKey{adminA})
	assertPKSet(t, "peerSubs after demotion", peerSubPKs(s), []cipher.PubKey{owner})
	assertBookkeepingMatchesSubs(t, s)
}

// TestSetAdminRoster_PromotionOfSelfWidensTheSubSet checks that a promoted visor picks up
// the members it did not follow before.
func TestSetAdminRoster_PromotionOfSelfWidensTheSubSet(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	owner, _ := cipher.GenerateKeyPair()
	adminA, _ := cipher.GenerateKeyPair()
	plainB, _ := cipher.GenerateKeyPair()

	s := newRosterSession(t, me, sk, Record{
		OwnerPK: owner,
		Role:    RoleMember,
		Members: []cipher.PubKey{owner, adminA, plainB, me},
	})

	if _, err := s.SetAdminRoster([]cipher.PubKey{adminA}); err != nil {
		t.Fatalf("seed SetAdminRoster: %v", err)
	}
	assertPKSet(t, "peerSubs as a plain member", peerSubPKs(s), []cipher.PubKey{owner, adminA})

	// Promote self.
	evicted, err := s.SetAdminRoster([]cipher.PubKey{adminA, me})
	if err != nil {
		t.Fatalf("promoting SetAdminRoster: %v", err)
	}
	if len(evicted) != 0 {
		t.Errorf("evicted = %v, want none — a promotion only widens the set", hexes(evicted))
	}
	assertPKSet(t, "peerSubs as an admin", peerSubPKs(s), []cipher.PubKey{owner, adminA, plainB})
	assertBookkeepingMatchesSubs(t, s)
}

// TestSetAdminRoster_CachesSnapshotOnRecord checks that the admins are copied into
// cfg.Record.Admins, which other AdministeredBy checks read.
func TestSetAdminRoster_CachesSnapshotOnRecord(t *testing.T) {
	me, sk := cipher.GenerateKeyPair()
	owner, _ := cipher.GenerateKeyPair()
	adminA, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()

	s := newRosterSession(t, me, sk, Record{
		OwnerPK: owner,
		Role:    RoleMember,
		Members: []cipher.PubKey{owner, adminA, me},
	})

	admins := []cipher.PubKey{adminA}
	if _, err := s.SetAdminRoster(admins); err != nil {
		t.Fatalf("SetAdminRoster: %v", err)
	}
	assertPKSet(t, "cached Record.Admins", s.cfg.Record.Admins, []cipher.PubKey{adminA})
	if !s.cfg.Record.AdministeredBy(adminA) {
		t.Error("AdministeredBy should see the newly cached admin")
	}

	admins[0] = other // caller mutates afterwards
	assertPKSet(t, "cached Record.Admins after the caller mutated its slice",
		s.cfg.Record.Admins, []cipher.PubKey{adminA})
}

// TestSetAdminRoster_PrefersLiveMembersSnapshot checks that the recompute reads s.members,
// which can be ahead of cfg.Record.Members.
func TestSetAdminRoster_PrefersLiveMembersSnapshot(t *testing.T) {
	me, sk := cipher.GenerateKeyPair() // founder → implicitly an admin
	stale, _ := cipher.GenerateKeyPair()
	fresh, _ := cipher.GenerateKeyPair()

	s := newRosterSession(t, me, sk, Record{
		OwnerPK: me,
		Role:    RoleOwner,
		Members: []cipher.PubKey{me, stale}, // the record it was opened with
	})

	// SetAllowlist installs the live snapshot, replacing `stale` with `fresh`.
	if _, err := s.SetAllowlist([]cipher.PubKey{me, fresh}); err != nil {
		t.Fatalf("SetAllowlist: %v", err)
	}
	assertPKSet(t, "peerSubs after the allowlist change", peerSubPKs(s), []cipher.PubKey{fresh})

	// As founder I am an admin, so desired == every member but me. If this
	// read cfg.Record.Members it would resurrect `stale` and drop `fresh`.
	if _, err := s.SetAdminRoster(nil); err != nil {
		t.Fatalf("SetAdminRoster: %v", err)
	}
	assertPKSet(t, "peerSubs after the admin recompute", peerSubPKs(s), []cipher.PubKey{fresh})
	assertBookkeepingMatchesSubs(t, s)
}

// --- teardown races ---------------------------------------------------------

// TestPeerSubReconcile_AfterCloseIsRefused checks that neither reconciler writes the nil
// peerSubs map after Close, which would panic.
func TestPeerSubReconcile_AfterCloseIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(s *Session, peer cipher.PubKey) ([]cipher.PubKey, error)
	}{
		{"SetAllowlist", func(s *Session, peer cipher.PubKey) ([]cipher.PubKey, error) {
			return s.SetAllowlist([]cipher.PubKey{s.cfg.MyPK, peer})
		}},
		{"SetAdminRoster", func(s *Session, peer cipher.PubKey) ([]cipher.PubKey, error) {
			return s.SetAdminRoster([]cipher.PubKey{peer})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			me, sk := cipher.GenerateKeyPair()
			peer, _ := cipher.GenerateKeyPair()
			s := newRosterSession(t, me, sk, Record{
				OwnerPK: me,
				Role:    RoleOwner,
				Members: []cipher.PubKey{me, peer},
			})

			if err := s.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			evicted, err := tc.call(s, peer)
			if !errors.Is(err, errSessionClosed) {
				t.Fatalf("%s after Close = %v, want errSessionClosed", tc.name, err)
			}
			if evicted != nil {
				t.Errorf("evicted = %v, want nil — a closed session has nothing to evict", hexes(evicted))
			}
			// And nothing was resurrected: the map stays nil, so a later
			// reconcile can't find a subscriber attached to a dead node.
			s.peerSubsMu.RLock()
			resurrected := len(s.peerSubs)
			s.peerSubsMu.RUnlock()
			if resurrected != 0 {
				t.Errorf("peerSubs has %d entries after Close, want none", resurrected)
			}
		})
	}
}
