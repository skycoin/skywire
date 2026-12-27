// Package group pkg/skychat/group/key_rotation_integration_test.go c3-app-chat
//
// dmsg-backed tests that a ban really cuts the member off, via the rotation leaf.
// Skipped under -short.
package group

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestKeyRotation_BanCutsOffTheBannedMember checks that the banned member's key opens
// nothing new, while earlier messages stay readable to the rest.
func TestKeyRotation_BanCutsOffTheBannedMember(t *testing.T) {
	nodes := newGroupEnvN(t, 3)
	a, b, c := nodes[0], nodes[1], nodes[2]

	rec, err := a.mgr.Create("sealed room", KindPrivate, nil)
	require.NoError(t, err, "Create")
	require.Len(t, rec.AESKey, 32)
	require.Zero(t, rec.KeyEpoch, "a fresh group starts at epoch 0")

	// Pre-admit both so the joins are answered "admitted" immediately.
	_, err = a.mgr.AddMember(rec.ID, b.pk)
	require.NoError(t, err)
	_, err = a.mgr.AddMember(rec.ID, c.pk)
	require.NoError(t, err)

	inv := inviteFor(t, a, rec.ID)
	joinedB, err := b.mgr.Join(inv)
	require.NoError(t, err, "B joins")
	joinedC, err := c.mgr.Join(inv)
	require.NoError(t, err, "C joins")

	// Both hold the founding key — this is what a ban used to leave
	// behind.
	keyBeforeBan := append([]byte(nil), rec.AESKey...)
	require.Equal(t, keyBeforeBan, joinedB.AESKey)
	require.Equal(t, keyBeforeBan, joinedC.AESKey)

	// Ban B. The moderation command rotates as its last step.
	banned, err := a.mgr.BanMember(rec.ID, b.pk)
	require.NoError(t, err, "BanMember")
	require.True(t, banned.Bans(b.pk))
	require.NotContains(t, banned.Members, b.pk)

	afterBan, ok, err := a.mgr.Get(rec.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, uint64(1), afterBan.KeyEpoch, "the ban must have rotated the key")
	require.NotEqual(t, keyBeforeBan, afterBan.AESKey, "the group is still on the key the banned peer holds")
	require.Len(t, afterBan.AESKey, 32)

	// Assert against the crypto, not the transport, since even a copy of the feed must be
	// useless to B.
	ct, nonce, err := Encrypt(afterBan.AESKey, []byte("after the ban"))
	require.NoError(t, err, "Encrypt under the rotated key")
	_, err = Decrypt(keyBeforeBan, ct, nonce)
	require.Error(t, err, "the banned peer's key still opens post-ban messages")

	// C, who stayed, converges onto the new epoch by unwrapping its own
	// sealed copy off A's feed.
	waitMember(t, c, rec.ID, func(r Record) bool { return r.KeyEpoch == 1 },
		"C never received the rotated key")
	onC, _, err := c.mgr.Get(rec.ID)
	require.NoError(t, err)
	require.Equal(t, afterBan.AESKey, onC.AESKey, "C converged on a different key than the admin issued")

	// And C can still read history from before the rotation: the retired
	// key is kept, so a re-key does not erase the room.
	histCT, histNonce, err := Encrypt(keyBeforeBan, []byte("before the ban"))
	require.NoError(t, err)
	plain, err := decryptWithRing(onC.DecryptionKeys(), histCT, histNonce)
	require.NoError(t, err, "pre-rotation history stopped opening for a remaining member")
	require.Equal(t, "before the ban", string(plain))
}

// TestKeyRotation_KickRotatesAndRejoinGetsTheNewKey checks that a kick also rotates, and
// a rejoin receives the current key.
func TestKeyRotation_KickRotatesAndRejoinGetsTheNewKey(t *testing.T) {
	a, b := newGroupEnv(t)

	rec, err := a.mgr.Create("sealed room", KindPrivate, nil)
	require.NoError(t, err)
	_, err = a.mgr.AddMember(rec.ID, b.pk)
	require.NoError(t, err)

	inv := inviteFor(t, a, rec.ID)
	joined, err := b.mgr.Join(inv)
	require.NoError(t, err)
	oldKey := append([]byte(nil), joined.AESKey...)

	_, err = a.mgr.RemoveMember(rec.ID, b.pk)
	require.NoError(t, err, "RemoveMember")

	afterKick, _, err := a.mgr.Get(rec.ID)
	require.NoError(t, err)
	require.Equal(t, uint64(1), afterKick.KeyEpoch, "a kick must rotate the key too")
	require.NotEqual(t, oldKey, afterKick.AESKey)

	// A kick is not a ban, so B is re-admitted with the current key and epoch.
	require.NoError(t, b.mgr.Leave(rec.ID))
	require.NoError(t, b.store.Delete(rec.ID))
	_, err = a.mgr.AddMember(rec.ID, b.pk)
	require.NoError(t, err)

	rejoined, err := b.mgr.RequestJoin(inviteFor(t, a, rec.ID), "")
	require.NoError(t, err, "a kicked peer should be able to rejoin")
	require.Equal(t, afterKick.AESKey, rejoined.AESKey, "the rejoiner did not get the current key")
	require.Equal(t, afterKick.KeyEpoch, rejoined.KeyEpoch, "the rejoiner's epoch disagrees with the group")
}

// TestKeyRotation_ManualRotateAndPlaintextRefusal checks that a manual rotation reaches
// members and is refused on a plaintext group.
func TestKeyRotation_ManualRotateAndPlaintextRefusal(t *testing.T) {
	a, b := newGroupEnv(t)

	priv, err := a.mgr.Create("sealed room", KindPrivate, nil)
	require.NoError(t, err)
	_, err = a.mgr.AddMember(priv.ID, b.pk)
	require.NoError(t, err)
	_, err = b.mgr.Join(inviteFor(t, a, priv.ID))
	require.NoError(t, err)

	rotated, err := a.mgr.RotateKey(priv.ID)
	require.NoError(t, err, "RotateKey")
	require.Equal(t, uint64(1), rotated.KeyEpoch)
	require.NotEqual(t, priv.AESKey, rotated.AESKey)

	waitMember(t, b, priv.ID, func(r Record) bool { return r.KeyEpoch == 1 },
		"B never received the manually rotated key")
	onB, _, err := b.mgr.Get(priv.ID)
	require.NoError(t, err)
	require.Equal(t, rotated.AESKey, onB.AESKey)

	// Rotating again advances the epoch rather than reusing it.
	again, err := a.mgr.RotateKey(priv.ID)
	require.NoError(t, err, "second RotateKey")
	require.Equal(t, uint64(2), again.KeyEpoch)
	require.NotEqual(t, rotated.AESKey, again.AESKey)

	// A public group has no key to rotate.
	pub, err := a.mgr.Create("open room", KindPublic, nil)
	require.NoError(t, err)
	_, err = a.mgr.RotateKey(pub.ID)
	require.ErrorIs(t, err, ErrKeyRotationNotEncrypted)

	// And a non-admin cannot rotate.
	_, err = b.mgr.RotateKey(priv.ID)
	require.Error(t, err, "a plain member rotated the group key")
	require.Contains(t, err.Error(), "admin")
}

// TestKeyRotation_MessagesSurviveTheRotationWindow checks that messages sent under the
// old key open from the ring.
func TestKeyRotation_MessagesSurviveTheRotationWindow(t *testing.T) {
	a, b := newGroupEnv(t)

	rec, err := a.mgr.Create("sealed room", KindPrivate, nil)
	require.NoError(t, err)
	_, err = a.mgr.AddMember(rec.ID, b.pk)
	require.NoError(t, err)
	_, err = b.mgr.Join(inviteFor(t, a, rec.ID))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	const beforeText = "sent before the re-key"
	require.NoError(t, a.mgr.SendToGroup(ctx, rec.ID, beforeText))
	waitInbox(t, b.inbox, "the pre-rotation message", hasText(beforeText))

	rotated, err := a.mgr.RotateKey(rec.ID)
	require.NoError(t, err, "RotateKey")
	require.Equal(t, uint64(1), rotated.KeyEpoch)

	// A publishes under the new key; B has to have applied the rotation to
	// read it. Re-send on a timer because convergence is asynchronous.
	const afterText = "sent after the re-key"
	go func() {
		for range 30 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				_ = a.mgr.SendToGroup(ctx, rec.ID, afterText) //nolint:errcheck
			}
		}
	}()
	require.NoError(t, a.mgr.SendToGroup(ctx, rec.ID, afterText))
	waitInbox(t, b.inbox, "the post-rotation message", hasText(afterText))

	// The earlier message is still in B's inbox — reading forward did not
	// invalidate what it had already decrypted.
	require.True(t, hasText(beforeText)(b.inbox.snapshot()),
		"the pre-rotation message vanished from the inbox")
}

// TestSealedGovernance_ConvergesAcrossVisors checks that a sealed ban reaches others, and
// a mute sealed under the new key converges, even if it outruns the rotation.
func TestSealedGovernance_ConvergesAcrossVisors(t *testing.T) {
	nodes := newGroupEnvN(t, 3)
	a, b, c := nodes[0], nodes[1], nodes[2]

	rec, err := a.mgr.Create("sealed room", KindPrivate, nil)
	require.NoError(t, err, "Create")
	require.True(t, rec.Encrypted())

	_, err = a.mgr.AddMember(rec.ID, b.pk)
	require.NoError(t, err)
	_, err = a.mgr.AddMember(rec.ID, c.pk)
	require.NoError(t, err)

	inv := inviteFor(t, a, rec.ID)
	_, err = b.mgr.Join(inv)
	require.NoError(t, err, "B joins")
	_, err = c.mgr.Join(inv)
	require.NoError(t, err, "C joins")

	_, err = a.mgr.BanMember(rec.ID, b.pk)
	require.NoError(t, err, "BanMember")

	waitMember(t, c, rec.ID, func(r Record) bool { return r.Bans(b.pk) },
		"C never applied the sealed ban")
	waitMember(t, c, rec.ID, func(r Record) bool { return r.KeyEpoch == 1 },
		"C never adopted the post-ban key")

	// Round two: issued under the rotated key.
	_, err = a.mgr.MuteMember(rec.ID, c.pk)
	require.NoError(t, err, "MuteMember")

	waitMember(t, c, rec.ID, func(r Record) bool { return containsPK(r.Muted, c.pk) },
		"C never applied a moderation leaf sealed under the rotated key")
}
