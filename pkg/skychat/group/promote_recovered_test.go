// Package group pkg/skychat/group/promote_recovered_test.go c3-app-chat
package group

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestDetectStale_PromotesPendingWithFreshSubscriber checks that a pending group becomes
// active once its subscriber receives again, even if the subscriber reconnected itself.
func TestDetectStale_PromotesPendingWithFreshSubscriber(t *testing.T) {
	me, _ := cipher.GenerateKeyPair()
	owner, _ := cipher.GenerateKeyPair()
	m := newStateTestManager(t, me)
	const id = "9861f2b2-6c70-4de9-a97b-f72236957d56"
	require.NoError(t, m.store.Put(Record{ID: id, OwnerPK: owner, Role: RoleMember, Status: StatusPending}))

	sess := &Session{}
	sess.lastInboundNs.Store(time.Now().UnixNano())
	installSession(m, id, sess)

	m.detectStaleAndReconnect(context.Background())

	got, ok, err := m.store.Get(id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, StatusActive, got.Status)
}

// pendingGroup is a pending member group with four peers and an owner feed,
// none of which has connected.
func pendingGroup(t *testing.T) (*Manager, string, *Session, []cipher.PubKey) {
	t.Helper()
	me, sk := cipher.GenerateKeyPair()
	owner := mustPK(t)
	peers := []cipher.PubKey{owner, mustPK(t), mustPK(t), mustPK(t)}
	m := newStateTestManager(t, me)
	id := uuid.NewString()
	seedRecord(t, m, id, owner, append([]cipher.PubKey{me}, peers...), StatusPending)
	sess := newRosterSession(t, me, sk, Record{ID: id, OwnerPK: owner, Role: RoleMember})
	for _, pk := range peers {
		sess.peerSubs[pk] = nonNilSubSentinel()
		sess.peerLastInboundNs[pk] = new(atomic.Int64)
	}
	sess.sub = nonNilSubSentinel()
	installSession(m, id, sess)
	return m, id, sess, peers
}

func groupStatus(t *testing.T, m *Manager, id string) Status {
	t.Helper()
	got, ok, err := m.store.Get(id)
	require.NoError(t, err)
	require.True(t, ok)
	return got.Status
}

// One fresh feed is enough to make a pending group active, however many of its
// members are offline. The fixture has no peer addresses, so reconnects fail.
func TestDetectStale_PromotesPendingWithOfflineMembers(t *testing.T) {
	now := time.Now().UnixNano()
	old := time.Now().Add(-2 * subscriberStaleThreshold).UnixNano()
	for name, tc := range map[string]struct {
		set  func(*Session, []cipher.PubKey)
		want Status
	}{
		"fresh peer feed": {
			func(s *Session, peers []cipher.PubKey) { s.peerLastInboundNs[peers[2]].Store(now) }, StatusActive,
		},
		"fresh owner feed": {
			func(s *Session, _ []cipher.PubKey) { s.subLastInboundNs.Store(now) }, StatusActive,
		},
		"nothing ever received": {
			func(*Session, []cipher.PubKey) {}, StatusPending,
		},
		"only old traffic": {
			func(s *Session, peers []cipher.PubKey) {
				s.peerLastInboundNs[peers[2]].Store(old)
				s.subLastInboundNs.Store(old)
			}, StatusPending,
		},
		// The session is seeded from the last stored message at open, which
		// says nothing about a connection.
		"only the session seed": {
			func(s *Session, _ []cipher.PubKey) { s.lastInboundNs.Store(now) }, StatusPending,
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, id, sess, peers := pendingGroup(t)
			tc.set(sess, peers)
			m.detectStaleAndReconnect(context.Background())
			require.Equal(t, tc.want, groupStatus(t, m, id))
		})
	}
}

// A failed connect leaves the owner feed stale, so the group stays pending.
func TestDetectStale_FailedConnectStaysPending(t *testing.T) {
	m, id, sess, _ := pendingGroup(t)
	require.Error(t, sess.Connect(context.Background()))
	require.True(t, sess.LegacySubLastInbound().IsZero(), "a failed connect is not a sign of life")

	m.detectStaleAndReconnect(context.Background())
	require.Equal(t, StatusPending, groupStatus(t, m, id))
}
