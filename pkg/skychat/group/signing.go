// Package group pkg/skychat/group/signing.go c3-app-chat
//
// Chat message signatures, so admin republishes are tamper-evident. An unsigned legacy leaf
// is accepted only on its named sender's own feed.
package group

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/skycoin/skywire/pkg/cipher"
)

// leafCanonicalVersion is the version byte of signed leaves. Bump it on incompatible field
// changes so old verifiers reject them instead of mis-verifying.
const leafCanonicalVersion byte = 1

// Sentinel errors. Callers errors.Is() against these; tests assert
// directly.
var (
	// ErrLeafBadSignature means the signature does not bind to SenderPK and the canonical bytes.
	// It wraps the cipher error.
	ErrLeafBadSignature = errors.New("group: leaf bad signature")

	// ErrLeafMissingSenderPK means SenderPK was zero at sign or verify time.
	ErrLeafMissingSenderPK = errors.New("group: leaf missing sender_pk")

	// ErrLeafUnknownCanonicalVersion means the leaf uses a newer canonical layout than this
	// binary knows.
	ErrLeafUnknownCanonicalVersion = errors.New("group: leaf unknown canonical version")

	// ErrLeafUnsignedLegacy means the Signature is zero. The inbox accepts it only on the named
	// sender's own feed.
	ErrLeafUnsignedLegacy = errors.New("group: leaf unsigned (legacy publisher)")
)

// canonicalBytesMessage returns the SHA-256 digest of the signed fields in fixed order.
// Adding a signed field REQUIRES bumping leafCanonicalVersion.
func canonicalBytesMessage(m Message) []byte {
	textLen := len(m.Text)
	cipherLen := len(m.Ciphertext)
	nonceLen := len(m.Nonce)

	// 1 + 33 + 8 + 4 + 4 + 4 = 54 fixed; pre-size with payload too.
	buf := make([]byte, 0, 54+textLen+cipherLen+nonceLen)
	buf = append(buf, leafCanonicalVersion)
	buf = append(buf, m.SenderPK[:]...)

	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(m.TS.UTC().UnixNano())) //nolint:gosec
	buf = append(buf, ts[:]...)

	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(textLen)) //nolint:gosec
	buf = append(buf, l[:]...)
	buf = append(buf, []byte(m.Text)...)

	binary.BigEndian.PutUint32(l[:], uint32(cipherLen)) //nolint:gosec
	buf = append(buf, l[:]...)
	buf = append(buf, m.Ciphertext...)

	binary.BigEndian.PutUint32(l[:], uint32(nonceLen)) //nolint:gosec
	buf = append(buf, l[:]...)
	buf = append(buf, m.Nonce...)

	sum := sha256.Sum256(buf)
	return sum[:]
}

// SignMessage sets m.Signature with sec. The caller must set m.SenderPK to match sec, and
// set m.TS. A zero SenderPK returns ErrLeafMissingSenderPK.
func SignMessage(m *Message, sec cipher.SecKey) error {
	if m == nil {
		return ErrLeafMissingSenderPK
	}
	if m.SenderPK == (cipher.PubKey{}) {
		return ErrLeafMissingSenderPK
	}
	sig, err := cipher.SignPayload(canonicalBytesMessage(*m), sec)
	if err != nil {
		return fmt.Errorf("sign leaf: %w", err)
	}
	m.Signature = sig
	return nil
}

// VerifyMessage checks m.Signature against m.SenderPK. A zero signature returns
// ErrLeafUnsignedLegacy so the caller decides. It runs on every inbound leaf.
func VerifyMessage(m Message) error {
	if m.SenderPK == (cipher.PubKey{}) {
		return ErrLeafMissingSenderPK
	}
	if m.Signature == (cipher.Sig{}) {
		return ErrLeafUnsignedLegacy
	}
	if err := cipher.VerifyPubKeySignedPayload(m.SenderPK, m.Signature, canonicalBytesMessage(m)); err != nil {
		return fmt.Errorf("%w: %w", ErrLeafBadSignature, err)
	}
	return nil
}
