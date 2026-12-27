// Package group pkg/skychat/group/filekey_test.go c3-app-chat
//
// Tests that attachment keys are scoped to one file in one group and ordered so they
// survive a key rotation.
package group

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDeriveFileKeyIsScopedAndDeterministic(t *testing.T) {
	groupKey := bytes.Repeat([]byte{0x01}, 32)

	k1, err := deriveFileKey(groupKey, "gid-a", "file-1")
	require.NoError(t, err)
	require.Len(t, k1, 32)

	again, err := deriveFileKey(groupKey, "gid-a", "file-1")
	require.NoError(t, err)
	require.Equal(t, k1, again, "the derivation is not deterministic — the same file would seal and open under different keys")

	// A different file, group or group key must give a different key, which bounds a leak and
	// covers ID collisions.
	other, err := deriveFileKey(groupKey, "gid-a", "file-2")
	require.NoError(t, err)
	require.NotEqual(t, k1, other, "two files in one group share a key")

	otherGroup, err := deriveFileKey(groupKey, "gid-b", "file-1")
	require.NoError(t, err)
	require.NotEqual(t, k1, otherGroup, "the same file id in two groups shares a key")

	otherEpoch, err := deriveFileKey(bytes.Repeat([]byte{0x02}, 32), "gid-a", "file-1")
	require.NoError(t, err)
	require.NotEqual(t, k1, otherEpoch, "a rotation did not change the file key")

	// And the group key itself is not recoverable by inspection — the
	// derived key must not simply BE it.
	require.NotEqual(t, groupKey, k1)
}

func TestDeriveFileKeyRejectsBadInput(t *testing.T) {
	_, err := deriveFileKey(bytes.Repeat([]byte{1}, 16), "g", "f")
	require.Error(t, err, "a short group key was accepted")
	_, err = deriveFileKey(bytes.Repeat([]byte{1}, 32), "g", "")
	require.Error(t, err, "an empty file id was accepted")
}

// A public group hands its key to whoever asks, so there is nothing to
// seal with and nothing gained by pretending otherwise.
func TestFileKeysAreAbsentForAPlaintextGroup(t *testing.T) {
	r := Record{ID: uuid.NewString(), Mode: ModePublic, Kind: KindPublic}
	seal, open, err := r.FileKeys("file-1")
	require.NoError(t, err)
	require.Nil(t, seal)
	require.Nil(t, open)
}

// TestFileKeysCoverTheRingCurrentFirst checks that sealing uses the current key, opening
// tries it first, and retired keys stay so older attachments still open.
func TestFileKeysCoverTheRingCurrentFirst(t *testing.T) {
	cur := bytes.Repeat([]byte{0xa1}, 32)
	old := bytes.Repeat([]byte{0xa0}, 32)
	r := Record{
		ID:       uuid.NewString(),
		Mode:     ModePrivate,
		Kind:     KindPrivate,
		AESKey:   cur,
		KeyEpoch: 1,
		KeyRing:  []GroupKey{{Epoch: 0, Key: old, AddedAt: time.Now().UTC()}},
	}

	seal, open, err := r.FileKeys("file-7")
	require.NoError(t, err)
	require.Len(t, open, 2, "the ring key is missing from the open set")

	wantCur, err := deriveFileKey(cur, r.ID, "file-7")
	require.NoError(t, err)
	wantOld, err := deriveFileKey(old, r.ID, "file-7")
	require.NoError(t, err)

	require.Equal(t, wantCur, seal, "sealing does not use the current key")
	require.Equal(t, wantCur, open[0], "the current key is not tried first")
	require.Equal(t, wantOld, open[1], "the retired key is not offered for older attachments")
}

// TestFileKeysFailWhenAnEncryptedGroupHoldsNoKey checks for an error, not a plaintext
// fallback, so a joiner awaiting admission cannot publish a readable file.
func TestFileKeysFailWhenAnEncryptedGroupHoldsNoKey(t *testing.T) {
	r := Record{ID: uuid.NewString(), Mode: ModePrivate, Kind: KindPrivate}
	_, _, err := r.FileKeys("file-1")
	require.Error(t, err)
}
