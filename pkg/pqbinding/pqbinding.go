// Package pqbinding pkg/pqbinding/pqbinding.go c0-com-crypto
//
// A binding ties a post-quantum identity to a secp256k1 key: the ML-KEM-768
// encapsulation key, the ML-DSA-65 public key and the digest of an offline
// recovery key, signed by the secp256k1 key. Design: docs/design/pq-identity.md §3 and §5.
package pqbinding

import (
	"bytes"
	"crypto/mlkem"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

const (
	// Label names the binding format. It is the first field of the signed bytes.
	Label = "skywire-pq-binding-v1"
	// IDLabel is the domain label hashed into an ID (docs/design/pq-identity.md §3).
	IDLabel = "skywire-id-v1"
	// KeyTypeMLKEM768MLDSA65 is the key type byte for secp256k1 with ML-KEM-768 and ML-DSA-65.
	KeyTypeMLKEM768MLDSA65 byte = 1

	// MLKEMKeySize is the size of an ML-KEM-768 encapsulation key.
	MLKEMKeySize = mlkem.EncapsulationKeySize768
	// MLDSAKeySize is the size of an ML-DSA-65 public key (FIPS 204, Table 2).
	MLDSAKeySize = 1952
)

var (
	// ErrLabel is returned for a binding with an unknown label.
	ErrLabel = errors.New("pq binding has an unknown label")
	// ErrKeySize is returned for a binding whose keys have the wrong size.
	ErrKeySize = errors.New("pq binding key has the wrong size")
	// ErrSignature is returned when the secp256k1 signature does not match.
	ErrSignature = errors.New("pq binding signature does not match its public key")
)

// Digest is a SHA-256 digest, written as hex in JSON.
type Digest [sha256.Size]byte

// Hex returns the digest as hex.
func (d Digest) Hex() string { return hex.EncodeToString(d[:]) }

// String implements fmt.Stringer.
func (d Digest) String() string { return d.Hex() }

// MarshalText implements encoding.TextMarshaler.
func (d Digest) MarshalText() ([]byte, error) { return []byte(d.Hex()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Digest) UnmarshalText(text []byte) error {
	b, err := hex.DecodeString(string(text))
	if err != nil {
		return err
	}
	if len(b) != len(d) {
		return fmt.Errorf("digest is %d bytes, want %d", len(b), len(d))
	}
	copy(d[:], b)
	return nil
}

// ID is the hash of a node's keys (docs/design/pq-identity.md §3). It is not
// used as an address yet.
type ID Digest

// Hex returns the ID as 64 hex characters.
func (id ID) Hex() string { return Digest(id).Hex() }

// String implements fmt.Stringer.
func (id ID) String() string { return id.Hex() }

// DNSLabel returns the ID as 52 lowercase unpadded base32 characters, the form
// cipher.PubKey.DNSLabel uses.
func (id ID) DNSLabel() string {
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(id[:]))
}

// MarshalText implements encoding.TextMarshaler.
func (id ID) MarshalText() ([]byte, error) { return Digest(id).MarshalText() }

// UnmarshalText implements encoding.TextUnmarshaler.
func (id *ID) UnmarshalText(text []byte) error { return (*Digest)(id).UnmarshalText(text) }

// Binding is a signed record binding PQ keys to a secp256k1 key.
type Binding struct {
	Label          string        `json:"label"`
	PK             cipher.PubKey `json:"pk"`
	MLKEMKey       []byte        `json:"mlkem768_key"`
	MLDSAKey       []byte        `json:"mldsa65_key"`
	RecoveryDigest Digest        `json:"recovery_digest"`
	Timestamp      int64         `json:"timestamp"`
	Signature      cipher.Sig    `json:"signature"`
}

// New builds a binding for sk's public key and signs it with sk.
func New(sk cipher.SecKey, mlkemKey, mldsaKey []byte, recoveryDigest Digest, at time.Time) (*Binding, error) {
	pk, err := sk.PubKey()
	if err != nil {
		return nil, err
	}
	b := &Binding{
		Label:          Label,
		PK:             pk,
		MLKEMKey:       bytes.Clone(mlkemKey),
		MLDSAKey:       bytes.Clone(mldsaKey),
		RecoveryDigest: recoveryDigest,
		Timestamp:      at.Unix(),
	}
	if err := b.checkFields(); err != nil {
		return nil, err
	}
	sig, err := cipher.SignPayload(b.signedBytes(), sk)
	if err != nil {
		return nil, err
	}
	b.Signature = sig
	return b, nil
}

// signedBytes is the fixed-layout form the signature covers: the label, the
// secp256k1 key, both PQ keys, the recovery digest and a big-endian timestamp.
func (b *Binding) signedBytes() []byte {
	out := make([]byte, 0, len(b.Label)+len(b.PK)+len(b.MLKEMKey)+len(b.MLDSAKey)+len(b.RecoveryDigest)+8)
	out = append(out, b.Label...)
	out = append(out, b.PK[:]...)
	out = append(out, b.MLKEMKey...)
	out = append(out, b.MLDSAKey...)
	out = append(out, b.RecoveryDigest[:]...)
	return binary.BigEndian.AppendUint64(out, uint64(b.Timestamp)) //nolint:gosec // a timestamp, sign bit included as is
}

func (b *Binding) checkFields() error {
	if b.Label != Label {
		return ErrLabel
	}
	if len(b.MLKEMKey) != MLKEMKeySize || len(b.MLDSAKey) != MLDSAKeySize {
		return ErrKeySize
	}
	if _, err := mlkem.NewEncapsulationKey768(b.MLKEMKey); err != nil {
		return fmt.Errorf("pq binding ML-KEM key: %w", err)
	}
	return nil
}

// Verify checks the label, the key sizes and the secp256k1 signature.
func (b *Binding) Verify() error {
	if err := b.checkFields(); err != nil {
		return err
	}
	if err := cipher.VerifyPubKeySignedPayload(b.PK, b.Signature, b.signedBytes()); err != nil {
		return fmt.Errorf("%w: %w", ErrSignature, err)
	}
	return nil
}

// SameContent reports whether b and other bind the same keys at the same time.
// Signatures are not compared, since both are checked by Verify.
func (b *Binding) SameContent(other *Binding) bool {
	if b == nil || other == nil {
		return b == other
	}
	return b.Label == other.Label && bytes.Equal(b.signedBytes(), other.signedBytes())
}

// ID returns the hash of the label, the key type byte and the three public keys.
func (b *Binding) ID() ID {
	h := sha256.New()
	h.Write([]byte(IDLabel))
	h.Write([]byte{KeyTypeMLKEM768MLDSA65})
	h.Write(b.PK[:])
	h.Write(b.MLKEMKey)
	h.Write(b.MLDSAKey)
	var id ID
	h.Sum(id[:0])
	return id
}

// RecoveryDigestOf returns the digest committed to for a recovery ML-DSA-65 public key.
func RecoveryDigestOf(recoveryKey []byte) Digest {
	return sha256.Sum256(recoveryKey)
}
