// Package group pkg/skychat/group/channel_private_integration_test.go c3-app-chat
//
// The dmsg-backed lane for KindChannelPrivate: an approved join that
// receives the key, a pre-seeded member that skips the queue, admins-only
// posting end to end, and the refusal of a requester whose build predates
// the kind. Skipped under -short like the rest of the dmsg lane.
package group

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestChannelPrivate_ApprovedJoinReadsButCannotPost(t *testing.T) {
	a, b := newGroupEnv(t)

	rec, err := a.mgr.Create("private news", KindChannelPrivate, nil)
	require.NoError(t, err)
	require.Equal(t, ModePrivate, rec.Mode)
	require.Len(t, rec.AESKey, 32)

	inv := inviteFor(t, a, rec.ID)
	require.Equal(t, KindChannelPrivate, inv.Kind)
	require.Empty(t, inv.AESKey, "the invite link must not carry the key")

	joined, err := b.mgr.Join(inv)
	require.NoError(t, err)
	require.Equal(t, StatusAwaitingApproval, joined.Status, "a private channel must not admit on a link alone")
	require.Empty(t, joined.AESKey)

	_, err = a.mgr.ApproveJoin(rec.ID, b.pk)
	require.NoError(t, err)
	waitStatus(t, b, rec.ID, StatusActive, "B never became active after approval")

	admitted, ok, err := b.mgr.Get(rec.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, KindChannelPrivate, admitted.Kind)
	require.Equal(t, rec.AESKey, admitted.AESKey, "the key must arrive with the approval")
	require.True(t, admitted.Channel())
	require.False(t, admitted.PeerBackfillEnabled())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err = b.mgr.SendToGroup(ctx, rec.ID, "subscriber reply")
	require.Error(t, err, "a subscriber must not post into a private channel")
	require.True(t, isPostNotPermitted(err), "want ErrPostNotPermitted, got %v", err)

	const secret = "sealed broadcast"
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				_ = a.mgr.SendToGroup(ctx, rec.ID, secret) //nolint:errcheck
			}
		}
	}()
	require.NoError(t, a.mgr.SendToGroup(ctx, rec.ID, secret))
	waitInbox(t, b.inbox, "the decrypted admin broadcast", hasText(secret))
}

// An admin may pre-seed who gets in, at create time or later. A pre-seeded
// PK joining with the invite is admitted at once with the key, and no
// request is queued.
func TestChannelPrivate_PreseededMemberSkipsApproval(t *testing.T) {
	nodes := newGroupEnvN(t, 3)
	a, b, c := nodes[0], nodes[1], nodes[2]

	rec, err := a.mgr.Create("private news", KindChannelPrivate, []cipher.PubKey{b.pk})
	require.NoError(t, err)
	_, err = a.mgr.AddMember(rec.ID, c.pk)
	require.NoError(t, err)

	inv := inviteFor(t, a, rec.ID)
	for _, n := range []*groupNode{b, c} {
		joined, err := n.mgr.Join(inv)
		require.NoError(t, err)
		require.Equal(t, StatusActive, joined.Status, "a pre-seeded member must not wait for approval")
		require.Equal(t, KindChannelPrivate, joined.Kind)
		require.Equal(t, rec.AESKey, joined.AESKey, "a pre-seeded member must receive the key")
	}

	reqs, err := a.mgr.PendingJoins(rec.ID)
	require.NoError(t, err)
	for _, q := range reqs {
		require.False(t, q.Pending(), "no request may be queued for a pre-seeded member")
	}
}

// A requester whose build predates the kind sends no KindsSupported. The
// admin refuses it outright, even when pre-seeded, and stores nothing, so
// the same PK can ask again after upgrading.
func TestChannelPrivate_OlderBuildIsRefused(t *testing.T) {
	a, b := newGroupEnv(t)

	rec, err := a.mgr.Create("private news", KindChannelPrivate, nil)
	require.NoError(t, err)
	_, err = a.mgr.SetJoinPoW(rec.ID, 0)
	require.NoError(t, err)
	handler := a.mgr.admissionHandler(rec.ID)

	oldReq := JoinRequest{GroupID: rec.ID, PK: b.pk, AskedAt: time.Now().UTC(), Status: JoinStatusPending}
	resp := handler(oldReq)
	require.Equal(t, JoinStatusDenied, resp.Status)
	require.Empty(t, resp.AESKey)
	require.Contains(t, resp.Reason, "newer")

	reqs, err := a.mgr.PendingJoins(rec.ID)
	require.NoError(t, err)
	require.Empty(t, reqs, "a refused old build must not be queued")

	_, err = a.mgr.AddMember(rec.ID, b.pk)
	require.NoError(t, err)
	resp = handler(oldReq)
	require.Equal(t, JoinStatusDenied, resp.Status, "pre-seeding must not let an old build in")
	require.Empty(t, resp.AESKey)

	current := oldReq
	current.KindsSupported = KindsSupported
	resp = handler(current)
	require.Equal(t, JoinStatusAdmitted, resp.Status, "the same PK on a current build is admitted")
	require.Equal(t, rec.AESKey, resp.AESKey)
	require.Equal(t, KindChannelPrivate, resp.GroupKind)
}
