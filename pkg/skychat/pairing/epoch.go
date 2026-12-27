// Package pairing pkg/skychat/pairing/epoch.go c3-app-chat
//
// Forward-secret epoch keys for a chat pair, derived from short-lived ratchet keys so that
// leaked identity keys cannot open past traffic once the ratchet secret is deleted.
package pairing

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"

	"github.com/skycoin/skywire/pkg/cipher"
)

// epochKDFInfo is the HKDF info string. It is versioned so a changed derivation gives a
// different key rather than reinterpreting the same secret.
const epochKDFInfo = "skychat:pair-epoch:v1"

// EpochIDLen is the length of the epoch ID on every message. It is not a security
// parameter, since a collision only costs one failed AEAD open.
const EpochIDLen = 8

// EpochID names one (my ratchet key, peer ratchet key) combination.
type EpochID [EpochIDLen]byte

// String renders the ID as hex, for logs and for the operator-facing
// epoch label in the UI.
func (e EpochID) String() string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 0, EpochIDLen*2)
	for _, b := range e {
		out = append(out, hexdigits[b>>4], hexdigits[b&0x0f])
	}
	return string(out)
}

// IsZero reports whether this is the zero ID, which is what a legacy
// (pre-ratchet) message carries.
func (e EpochID) IsZero() bool { return e == EpochID{} }

// MarshalText and UnmarshalText render an EpochID as hex in JSON, as on the wire, instead
// of an array of 8 integers.
func (e EpochID) MarshalText() ([]byte, error) { return []byte(e.String()), nil }

// UnmarshalText parses the hex form.
func (e *EpochID) UnmarshalText(b []byte) error {
	id, err := parseEpochID(string(b))
	if err != nil {
		return err
	}
	*e = id
	return nil
}

// computeEpochID derives the epoch ID from two ratchet public keys. It sorts them first so
// both sides get the same ID.
func computeEpochID(a, b cipher.PubKey) EpochID {
	h := sha256.New()
	first, second := a, b
	if bytes.Compare(a[:], b[:]) > 0 {
		first, second = b, a
	}
	_, _ = h.Write([]byte(epochKDFInfo)) //nolint:errcheck // hash.Write never errors
	_, _ = h.Write(first[:])             //nolint:errcheck
	_, _ = h.Write(second[:])            //nolint:errcheck
	var id EpochID
	copy(id[:], h.Sum(nil))
	return id
}

// deriveEpochKey returns the epoch ID and symmetric key for our ratchet secret and the
// peer's ratchet public key. The peer derives the same key from its own side.
func deriveEpochKey(myRatchetSK cipher.SecKey, myRatchetPK, peerRatchetPK cipher.PubKey) (EpochID, pairKey, error) {
	if peerRatchetPK == (cipher.PubKey{}) {
		return EpochID{}, nil, errNoPeerRatchet
	}
	shared, err := skycipher.ECDH(skycipher.PubKey(peerRatchetPK), skycipher.SecKey(myRatchetSK))
	if err != nil {
		return EpochID{}, nil, fmt.Errorf("pairing: epoch: derive ECDH: %w", err)
	}
	id := computeEpochID(myRatchetPK, peerRatchetPK)
	key := make([]byte, chacha20poly1305.KeySize)
	// Salting with the epoch ID binds the key to these two ratchet keys, so a replayed
	// announcement cannot reuse a key under a new ID.
	r := hkdf.New(sha256.New, shared, id[:], []byte(epochKDFInfo))
	if _, err := io.ReadFull(r, key); err != nil {
		return EpochID{}, nil, fmt.Errorf("pairing: epoch: hkdf: %w", err)
	}
	return id, key, nil
}
