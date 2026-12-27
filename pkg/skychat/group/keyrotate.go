// Package group pkg/skychat/group/keyrotate.go c3-app-chat
//
// Sends a new group key in keys/ leaves, one wrap per remaining member under ECDH with a
// throwaway key, addressed by a blinded tag. Only current admins' leaves count.
package group

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	skycipher "github.com/skycoin/skycoin/src/cipher"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/skycoin/skywire/pkg/cipher"
)

// KeyPathPrefix is the CXO path prefix for signed key rotations,
// "<KeyPathPrefix>/<seq>".
const KeyPathPrefix = "keys"

// Sentinel errors for the rotation path.
var (
	// ErrKeyRotationNotEncrypted is returned for a plaintext group, which has no key to
	// rotate.
	ErrKeyRotationNotEncrypted = errors.New("group: key rotation: group is not encrypted")

	// errNoGroupKey means we hold no key at all for an encrypted group —
	// a joiner whose admission response is still in flight.
	errNoGroupKey = errors.New("group: no group key available")
)

// KeyWrap is the group key sealed for exactly one recipient.
type KeyWrap struct {
	// RecipientPK is zero in new rotations (Tag replaces it). It is still read for older
	// leaves and stays in the canonical bytes so their signatures verify.
	RecipientPK cipher.PubKey `json:"recipient_pk"`

	// Tag is a digest of the wrap's ECDH secret, so only the recipient can find it. It is
	// signed, so nobody can rewrite it to hide a member's wrap.
	Tag []byte `json:"tag,omitempty"`

	// Sealed is a 12-byte nonce then the ChaCha20-Poly1305 ciphertext and tag of the group
	// key, under the ECDH of EphPK's secret and this recipient.
	Sealed []byte `json:"sealed"`

	// EphPK is the throwaway public key used to seal, the same on every wrap. It is zero on
	// older rotations, which use the issuer's PK and sign without it.
	EphPK cipher.PubKey `json:"eph_pk,omitempty"`
}

// sealerPK returns the key that sealed this wrap, the ephemeral one or, on older leaves,
// the issuer's identity key.
func (w KeyWrap) sealerPK(issuerPK cipher.PubKey) cipher.PubKey {
	if w.EphPK != (cipher.PubKey{}) {
		return w.EphPK
	}
	return issuerPK
}

// Ephemeral reports whether a throwaway wrap key was used, so the issuer's later
// identity compromise cannot open the rotation.
func (m KeyMutation) Ephemeral() bool {
	if len(m.Wraps) == 0 {
		return false
	}
	for _, w := range m.Wraps {
		if w.EphPK == (cipher.PubKey{}) {
			return false
		}
	}
	return true
}

// KeyMutation is one signed rotation, a new epoch with sealed copies of its key.
// ParentSeq is present but unused (replay_guard.go).
type KeyMutation struct {
	GroupID uuid.UUID `json:"group_id"`

	// Epoch is the new key's generation, always greater than the epoch
	// the issuer held when it rotated.
	Epoch uint64 `json:"epoch"`

	// Wraps is one entry per recipient. Order does not matter, as the canonical bytes sort.
	Wraps []KeyWrap `json:"wraps"`

	ParentSeq uint64        `json:"parent_seq"`
	IssuedAt  time.Time     `json:"issued_at"`
	IssuerPK  cipher.PubKey `json:"issuer_pk"`
	Signature cipher.Sig    `json:"signature"`
}

// wrapFor returns the legacy wrap addressed to pk by name. Only finds
// pre-blinding wraps; wrapForRecipient is the one the receive path uses.
func (m KeyMutation) wrapFor(pk cipher.PubKey) (KeyWrap, bool) {
	for _, w := range m.Wraps {
		if w.RecipientPK != (cipher.PubKey{}) && w.RecipientPK == pk {
			return w, true
		}
	}
	return KeyWrap{}, false
}

// wrapForRecipient returns our wrap, by tag, or by name on older leaves. A wrap with an
// unusable sealer PK is skipped, not fatal.
func (m KeyMutation) wrapForRecipient(mySK cipher.SecKey, myPK cipher.PubKey) (KeyWrap, bool) {
	tags := make(map[cipher.PubKey][]byte, 1)
	for _, w := range m.Wraps {
		if w.RecipientPK != (cipher.PubKey{}) {
			if w.RecipientPK == myPK {
				return w, true
			}
			continue
		}
		if len(w.Tag) == 0 {
			continue
		}
		sealer := w.sealerPK(m.IssuerPK)
		mine, ok := tags[sealer]
		if !ok {
			shared, err := deriveWrapKey(mySK, sealer)
			if err != nil {
				continue
			}
			mine = wrapTag(shared)
			tags[sealer] = mine
		}
		if bytes.Equal(w.Tag, mine) {
			return w, true
		}
	}
	return KeyWrap{}, false
}

// Recipients returns the addressed PKs in wire order, empty for a blinded rotation.
func (m KeyMutation) Recipients() []cipher.PubKey {
	out := make([]cipher.PubKey, 0, len(m.Wraps))
	for _, w := range m.Wraps {
		if w.RecipientPK == (cipher.PubKey{}) {
			continue
		}
		out = append(out, w.RecipientPK)
	}
	return out
}

// canonicalBytesKey returns the signed bytes of a rotation. Wraps are length-prefixed and
// sorted, so lists cannot collide and order on the wire is free.
func canonicalBytesKey(m KeyMutation) []byte {
	wraps := make([]KeyWrap, len(m.Wraps))
	copy(wraps, m.Wraps)
	// Sort on recipient and tag, since blinded recipients are all zero and sort.Slice is not
	// stable, which would make the signature nondeterministic.
	sort.Slice(wraps, func(i, j int) bool {
		a := wraps[i].RecipientPK.Hex() + "|" + hex.EncodeToString(wraps[i].Tag)
		b := wraps[j].RecipientPK.Hex() + "|" + hex.EncodeToString(wraps[j].Tag)
		return a < b
	})
	wh := sha256.New()
	for _, w := range wraps {
		_, _ = wh.Write(w.RecipientPK[:]) //nolint:errcheck // hash.Write never errors
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(w.Sealed)))
		_, _ = wh.Write(n[:])     //nolint:errcheck
		_, _ = wh.Write(w.Sealed) //nolint:errcheck
		// Fold EphPK in only when set, so old signatures verify. It must be signed, or a swapped
		// value would make the wrap silently unopenable.
		if w.EphPK != (cipher.PubKey{}) {
			_, _ = wh.Write(w.EphPK[:]) //nolint:errcheck
		}
		// Fold Tag in only when set, so pre-blinding signatures still verify.
		if len(w.Tag) > 0 {
			_, _ = wh.Write(w.Tag) //nolint:errcheck
		}
	}

	buf := make([]byte, 0, 1+1+16+8+32+8+8+33)
	buf = append(buf, gossipCanonicalVersion, domainKey)
	buf = append(buf, m.GroupID[:]...)
	var epoch [8]byte
	binary.BigEndian.PutUint64(epoch[:], m.Epoch)
	buf = append(buf, epoch[:]...)
	buf = append(buf, wh.Sum(nil)...)
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], m.ParentSeq)
	buf = append(buf, seq[:]...)
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(m.IssuedAt.UTC().UnixNano())) //nolint:gosec
	buf = append(buf, ts[:]...)
	buf = append(buf, m.IssuerPK[:]...)
	sum := sha256.Sum256(buf)
	return sum[:]
}

// keyRequiredFieldsOK checks zero values for sign and verify. No wraps is refused, as
// nobody could open the key.
func keyRequiredFieldsOK(m KeyMutation) bool {
	if m.GroupID == (uuid.UUID{}) || m.IssuedAt.IsZero() || len(m.Wraps) == 0 {
		return false
	}
	for _, w := range m.Wraps {
		// Addressed either way — by name on a pre-blinding leaf, by tag
		// on a current one. A wrap with neither is addressed to nobody.
		if w.RecipientPK == (cipher.PubKey{}) && len(w.Tag) == 0 {
			return false
		}
		if len(w.Sealed) == 0 {
			return false
		}
	}
	return true
}

// SignKey fills in IssuerPK + Signature on m using sec. Caller owns
// GroupID / Epoch / Wraps / ParentSeq / IssuedAt.
func SignKey(m *KeyMutation, sec cipher.SecKey) error {
	if m == nil {
		return ErrGossipMissingFields
	}
	if !keyRequiredFieldsOK(*m) {
		return ErrGossipMissingFields
	}
	pk, err := sec.PubKey()
	if err != nil {
		return fmt.Errorf("derive issuer pubkey: %w", err)
	}
	m.IssuerPK = pk
	sig, err := cipher.SignPayload(canonicalBytesKey(*m), sec)
	if err != nil {
		return fmt.Errorf("sign key mutation: %w", err)
	}
	m.Signature = sig
	return nil
}

// VerifyKey checks the signature only. applyKeyLeaf checks that the issuer is an admin
// and the epoch advances.
func VerifyKey(m KeyMutation) error {
	if !keyRequiredFieldsOK(m) || m.IssuerPK == (cipher.PubKey{}) || m.Signature == (cipher.Sig{}) {
		return ErrGossipMissingFields
	}
	if err := cipher.VerifyPubKeySignedPayload(m.IssuerPK, m.Signature, canonicalBytesKey(m)); err != nil {
		return fmt.Errorf("%w: %v", ErrGossipBadSignature, err)
	}
	return nil
}

// MarshalKey returns the JSON wire encoding of m.
func MarshalKey(m KeyMutation) ([]byte, error) { return json.Marshal(m) }

// UnmarshalKey decodes a JSON wire envelope into a KeyMutation and
// verifies the signature.
func UnmarshalKey(data []byte) (KeyMutation, error) {
	var m KeyMutation
	if err := json.Unmarshal(data, &m); err != nil {
		return KeyMutation{}, fmt.Errorf("decode key mutation: %w", err)
	}
	if err := VerifyKey(m); err != nil {
		return KeyMutation{}, err
	}
	return m, nil
}

// deriveWrapKey returns the 32-byte ECDH secret of mySK and peerPK, which the peer
// derives from the other halves.
func deriveWrapKey(mySK cipher.SecKey, peerPK cipher.PubKey) ([]byte, error) {
	key, err := skycipher.ECDH(skycipher.PubKey(peerPK), skycipher.SecKey(mySK))
	if err != nil {
		return nil, fmt.Errorf("group: key wrap: derive ECDH: %w", err)
	}
	if len(key) != chacha20poly1305.KeySize {
		// skycoin/cipher.ECDH SHA256s the shared point, so this only
		// fires if upstream changed the digest.
		return nil, fmt.Errorf("group: key wrap: ECDH key length %d != %d",
			len(key), chacha20poly1305.KeySize)
	}
	return key, nil
}

// wrapTagLen is the tag digest bytes on the wire, far past collision concern for a few
// hundred wraps.
const wrapTagLen = 16

// wrapTagLabel domain-separates the tag digest from the wrap's AEAD key, both derived
// from one ECDH secret.
const wrapTagLabel = "skychat-group-wrap-tag-v1"

// wrapTag derives a wrap's address from its ECDH secret. It changes every rotation, so
// tags reveal nothing and cannot be linked.
func wrapTag(shared []byte) []byte {
	h := sha256.New()
	_, _ = h.Write([]byte(wrapTagLabel)) //nolint:errcheck // hash.Write never errors
	_, _ = h.Write(shared)               //nolint:errcheck
	return h.Sum(nil)[:wrapTagLen]
}

// sealGroupKey seals groupKey under the rotation's ephemeral secret, not the identity
// key. It returns [nonce | ct+tag] and the wrap tag.
func sealGroupKey(sealerSK cipher.SecKey, recipientPK cipher.PubKey, groupKey []byte) ([]byte, []byte, error) {
	if len(groupKey) != 32 {
		return nil, nil, fmt.Errorf("group: key wrap: group key must be 32 bytes, got %d", len(groupKey))
	}
	wk, err := deriveWrapKey(sealerSK, recipientPK)
	if err != nil {
		return nil, nil, err
	}
	sealed, err := sealGroupKeyWith(wk, groupKey)
	if err != nil {
		return nil, nil, err
	}
	return sealed, wrapTag(wk), nil
}

// sealGroupKeyWith is sealGroupKey once the shared secret is already in
// hand, so a caller that also needs the tag pays for one ECDH, not two.
func sealGroupKeyWith(wk, groupKey []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(wk)
	if err != nil {
		return nil, fmt.Errorf("group: key wrap: aead init: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("group: key wrap: nonce: %w", err)
	}
	out := make([]byte, aead.NonceSize(), aead.NonceSize()+len(groupKey)+aead.Overhead())
	copy(out, nonce)
	return aead.Seal(out, nonce, groupKey, nil), nil
}

// openGroupKey unseals our wrap, given the sealer's PK (KeyWrap.sealerPK).
func openGroupKey(mySK cipher.SecKey, sealerPK cipher.PubKey, sealed []byte) ([]byte, error) {
	wk, err := deriveWrapKey(mySK, sealerPK)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(wk)
	if err != nil {
		return nil, fmt.Errorf("group: key wrap: aead init: %w", err)
	}
	if len(sealed) < aead.NonceSize()+aead.Overhead() {
		return nil, errors.New("group: key wrap: sealed blob too short")
	}
	pt, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], nil)
	if err != nil {
		return nil, fmt.Errorf("group: key wrap: open: %w", err)
	}
	if len(pt) != 32 {
		return nil, fmt.Errorf("group: key wrap: unwrapped key is %d bytes, want 32", len(pt))
	}
	return pt, nil
}

// buildKeyMutation seals key for each recipient and signs, skipping unusable PKs. Never
// store or return ephSK, as discarding it gives forward secrecy.
func buildKeyMutation(gid uuid.UUID, epoch uint64, key []byte, recipients []cipher.PubKey, mySK cipher.SecKey, at time.Time) (KeyMutation, []cipher.PubKey, error) {
	ephPK, ephSK := cipher.GenerateKeyPair()

	m := KeyMutation{GroupID: gid, Epoch: epoch, IssuedAt: at.UTC()}
	var skipped []cipher.PubKey
	for _, pk := range recipients {
		sealed, tag, err := sealGroupKey(ephSK, pk, key)
		if err != nil {
			skipped = append(skipped, pk)
			continue
		}
		// Leave RecipientPK zero, or each rotation would publish the roster in the clear.
		m.Wraps = append(m.Wraps, KeyWrap{Sealed: sealed, EphPK: ephPK, Tag: tag})
	}
	// Sign with the identity key, since applyKeyLeaf's admin gate reads IssuerPK.
	if err := SignKey(&m, mySK); err != nil {
		return KeyMutation{}, skipped, fmt.Errorf("group: key rotation: sign: %w", err)
	}
	return m, skipped, nil
}
