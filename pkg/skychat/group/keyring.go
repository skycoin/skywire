// Package group pkg/skychat/group/keyring.go c3-app-chat
//
// The group's key history. The current key encrypts, and KeyRing keeps older keys so
// earlier messages still open after a rotation.
package group

import (
	"bytes"
	"time"
)

// maxKeyRing bounds superseded keys, since admins can rotate at will. Past it, messages
// under the oldest keys stop opening.
const maxKeyRing = 32

// GroupKey is one retired group key, kept so old messages still open.
type GroupKey struct {
	// Epoch is the key's generation. Matches the KeyMutation that
	// distributed it, or 0 for the group's create-time key.
	Epoch uint64 `json:"epoch"`

	// Key is the 32-byte key, memory only. The store writes Sealed instead, and the tag keeps
	// pre-sealing records readable.
	Key []byte `json:"key,omitempty"`

	// Sealed is Key encrypted at rest. Present on disk, absent in
	// memory; never populate it by hand. See store_seal.go.
	Sealed []byte `json:"key_sealed,omitempty"`

	// AddedAt is when this visor learned the key, used to order eviction, so a peer's skewed
	// clock cannot make us drop a needed key.
	AddedAt time.Time `json:"added_at"`
}

// KeyState is a snapshot of a record's key material, the shape the
// session hands to the Manager for persistence. Parallel to ModState.
type KeyState struct {
	Epoch   uint64
	Key     []byte
	KeyRing []GroupKey
}

// keyStateOf builds a snapshot from a Record.
func keyStateOf(r Record) KeyState {
	return KeyState{
		Epoch:   r.KeyEpoch,
		Key:     append([]byte(nil), r.AESKey...),
		KeyRing: copyKeyRing(r.KeyRing),
	}
}

// applyTo writes the snapshot onto a Record.
func (k KeyState) applyTo(r *Record) {
	r.KeyEpoch = k.Epoch
	r.AESKey = append([]byte(nil), k.Key...)
	r.KeyRing = copyKeyRing(k.KeyRing)
}

// keysKeep takes over the keys of the record held before a rejoin, so
// messages from before it stay readable.
func (r *Record) keysKeep(held *Record) {
	if held == nil || len(held.AESKey) != 32 {
		return
	}
	epoch, key := r.KeyEpoch, r.AESKey
	r.AESKey, r.KeyEpoch, r.KeyIssuedAt = held.AESKey, held.KeyEpoch, held.KeyIssuedAt
	r.KeyRing = copyKeyRing(held.KeyRing)
	now := time.Now()
	r.installKey(epoch, key, now, now)
}

func copyKeyRing(in []GroupKey) []GroupKey {
	if len(in) == 0 {
		return nil
	}
	out := make([]GroupKey, len(in))
	for i, k := range in {
		out[i] = GroupKey{Epoch: k.Epoch, Key: append([]byte(nil), k.Key...), AddedAt: k.AddedAt}
	}
	return out
}

// installKey adds a key, promoting it by epoch then issuedAt, and reports change. A
// losing key still joins the ring, since messages may use it. at only orders the ring.
func (r *Record) installKey(epoch uint64, key []byte, issuedAt, at time.Time) bool {
	if len(key) != 32 {
		return false
	}
	if r.holdsKey(epoch, key) {
		return false
	}
	supersedes := epoch > r.KeyEpoch ||
		(epoch == r.KeyEpoch && len(r.AESKey) == 32 && issuedAt.After(r.KeyIssuedAt))
	if !supersedes {
		// Loser branch, or a key from before our current epoch: keep it
		// for decryption only.
		r.ringPush(GroupKey{Epoch: epoch, Key: append([]byte(nil), key...), AddedAt: at.UTC()})
		return true
	}
	if len(r.AESKey) == 32 {
		r.ringPush(GroupKey{Epoch: r.KeyEpoch, Key: append([]byte(nil), r.AESKey...), AddedAt: at.UTC()})
	}
	r.AESKey = append([]byte(nil), key...)
	r.KeyEpoch = epoch
	r.KeyIssuedAt = issuedAt.UTC()
	return true
}

// holdsKey reports whether this (epoch, key) pair is known. It compares key bytes, so two
// admins' same-numbered keys both count as new.
func (r Record) holdsKey(epoch uint64, key []byte) bool {
	if r.KeyEpoch == epoch && bytes.Equal(r.AESKey, key) {
		return true
	}
	for _, k := range r.KeyRing {
		if k.Epoch == epoch && bytes.Equal(k.Key, key) {
			return true
		}
	}
	return false
}

// ringPush prepends to the ring (newest first) and trims to maxKeyRing,
// dropping the oldest.
func (r *Record) ringPush(k GroupKey) {
	r.KeyRing = append([]GroupKey{k}, r.KeyRing...)
	if len(r.KeyRing) > maxKeyRing {
		r.KeyRing = r.KeyRing[:maxKeyRing]
	}
}

// DecryptionKeys returns keys to try, current first. Trial is safe under AES-GCM, and an
// epoch field on Message would break existing signatures.
func (r Record) DecryptionKeys() [][]byte {
	out := make([][]byte, 0, 1+len(r.KeyRing))
	if len(r.AESKey) == 32 {
		out = append(out, r.AESKey)
	}
	for _, k := range r.KeyRing {
		if len(k.Key) == 32 {
			out = append(out, k.Key)
		}
	}
	return out
}

// decryptWithRing opens a message body with the first key that works.
func decryptWithRing(keys [][]byte, ciphertext, nonce []byte) ([]byte, error) {
	var firstErr error
	for _, k := range keys {
		pt, err := Decrypt(k, ciphertext, nonce)
		if err == nil {
			return pt, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = errNoGroupKey
	}
	return nil, firstErr
}
