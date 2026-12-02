// Package group pkg/skychat/group/channel_private_test.go c3-app-chat
// tests for KindChannelPrivate: private for admission and encryption, a
// channel for posting and serving, and refused to builds that predate it.
package group

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

func TestChannelPrivate_KindPredicates(t *testing.T) {
	tests := []struct {
		kind    Kind
		channel bool
		private bool
	}{
		{KindPublic, false, false},
		{KindPrivate, false, true},
		{KindChannel, true, false},
		{KindChannelPrivate, true, true},
	}
	for _, tt := range tests {
		require.True(t, tt.kind.IsValid(), tt.kind)
		require.Equal(t, tt.channel, tt.kind.Channel(), "%s Channel", tt.kind)
		require.Equal(t, tt.private, tt.kind.Private(), "%s Private", tt.kind)
		require.Contains(t, KindsSupported, tt.kind)
	}
	require.Equal(t, Kind("private-channel"), KindChannelPrivate, "the wire value is fixed once shipped")
	require.False(t, Kind("private-group").IsValid())
}

// Every predicate that means "channel" and every one that means "private"
// must hold at once, with no moderation flag involved.
func TestChannelPrivate_RecordPredicates(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	admin, _ := cipher.GenerateKeyPair()
	member, _ := cipher.GenerateKeyPair()
	r := Record{
		ID: "pc", OwnerPK: owner, Kind: KindChannelPrivate, Mode: modeForKind(KindChannelPrivate),
		Admins:  []cipher.PubKey{owner, admin},
		Members: []cipher.PubKey{owner, admin, member},
	}

	require.Equal(t, ModePrivate, r.Mode)
	require.True(t, r.Encrypted())
	require.Equal(t, JoinApproval, r.JoinPolicy())
	require.Equal(t, JoinApproval, KindChannelPrivate.Policy())
	require.True(t, r.Channel())
	require.False(t, r.ReadOnly)
	require.Equal(t, PostAdminsOnly, r.PostPolicy(), "admins-only without the ReadOnly flag")
	require.False(t, r.PeerBackfillEnabled())
	r.PeerBackfillDisabled = false
	require.False(t, r.PeerBackfillEnabled(), "the stored flag cannot turn backfill on")

	for _, pk := range []cipher.PubKey{owner, admin} {
		ok, _ := r.CanPost(pk)
		require.True(t, ok, "an admin must be able to post")
	}
	ok, reason := r.CanPost(member)
	require.False(t, ok)
	require.Contains(t, reason, "channel")
	require.Equal(t, PostBlockChannel, r.PostBlock(member))

	fromAdmin := desiredPeerSubsForRole(r, owner, defaultPeerFanout)
	require.Len(t, fromAdmin, 1, "an admin follows only the other admin")
	require.Contains(t, fromAdmin, admin)
	fromMember := desiredPeerSubsForRole(r, member, defaultPeerFanout)
	require.Len(t, fromMember, 2, "a subscriber follows only the admins")
	require.NotContains(t, fromMember, member)

	require.True(t, GroupDescriptor{Kind: KindChannelPrivate}.Channel())
	require.True(t, CatalogEntry{Kind: KindChannelPrivate}.Channel())
}

// The reader-side gate drops a subscriber's leaf of any age, and Send
// refuses before publishing.
func TestChannelPrivate_ReaderGateAndSendRefusal(t *testing.T) {
	selfPK, _ := cipher.GenerateKeyPair()
	adminPK, _ := cipher.GenerateKeyPair()
	key, err := GenerateAESKey()
	require.NoError(t, err)
	s := &Session{
		cfg: Config{
			MyPK: selfPK,
			Record: Record{
				ID:      uuid.NewString(),
				OwnerPK: adminPK,
				Admins:  []cipher.PubKey{adminPK},
				Members: []cipher.PubKey{adminPK, selfPK},
				Kind:    KindChannelPrivate,
				Mode:    ModePrivate,
				AESKey:  key,
			},
		},
		members: []cipher.PubKey{adminPK, selfPK},
		log:     logging.MustGetLogger("group.channel-private-test"),
	}
	for _, ts := range []time.Time{time.Now().Add(-24 * time.Hour), time.Now()} {
		ok, why := s.senderAllowedToPost(selfPK, ts)
		require.False(t, ok, "a subscriber leaf must be dropped whatever its age")
		require.Contains(t, why, "channel")
		ok, _ = s.senderAllowedToPost(adminPK, ts)
		require.True(t, ok)
	}
	require.False(t, s.shouldMirrorLeaves(), "a subscriber must not mirror the room")

	s.pub = newInProcessPublisher(t, mustSecKey(t))
	err = s.Send("hello")
	require.Error(t, err)
	require.True(t, isPostNotPermitted(err), "want ErrPostNotPermitted, got %v", err)
}

// A private channel invite is ModePrivate and carries no key. A kind that
// contradicts the mode is refused.
func TestChannelPrivate_InviteAndJoinedKind(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	inv := Invite{ID: "pc", Name: "news", OwnerPK: owner, Port: 40002, Mode: ModePrivate, Kind: KindChannelPrivate}
	link, err := EncodeInvite(inv)
	require.NoError(t, err)
	back, err := DecodeInvite(link)
	require.NoError(t, err)
	require.Equal(t, KindChannelPrivate, back.InviteKind())
	require.Empty(t, back.AESKey)

	_, err = EncodeInvite(Invite{ID: "x", OwnerPK: owner, Port: 1, Mode: ModePublic, Kind: KindChannelPrivate})
	require.Error(t, err, "private-channel with mode=public must be refused")

	require.Equal(t, KindChannelPrivate, joinedKind(Invite{Mode: ModePrivate}, JoinResponseMsg{GroupKind: KindChannelPrivate}))
	require.Equal(t, KindChannelPrivate, joinedKind(back, JoinResponseMsg{}))
}

// A join request frame from a build that predates KindsSupported decodes
// with none, and such a requester understands only the three older kinds.
func TestChannelPrivate_OlderRequesterDoesNotUnderstandKind(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	old, err := json.Marshal(map[string]any{
		"kind": frameKindJoinRequest, "group_id": "pc", "requester_pk": pk, "ts": time.Now().UTC(),
	})
	require.NoError(t, err)
	msg, err := decodeJoinRequest(old)
	require.NoError(t, err)
	require.Empty(t, msg.KindsSupported)

	req := JoinRequest{KindsSupported: msg.KindsSupported}
	for _, k := range []Kind{KindPublic, KindPrivate, KindChannel} {
		require.True(t, req.KindUnderstood(k), k)
	}
	require.False(t, req.KindUnderstood(KindChannelPrivate))

	current := NewJoinRequest("pc", pk, "", 0)
	require.True(t, JoinRequest{KindsSupported: current.KindsSupported}.KindUnderstood(KindChannelPrivate))
}
