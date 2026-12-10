// Package pqbinding pkg/pqbinding/pqbinding.go c0-com-crypto
//
// A binding ties a post-quantum identity to a secp256k1 key: the ML-KEM-768
// encapsulation key, the ML-DSA-65 public key and the digest of an offline
// recovery key, signed by the secp256k1 key and by the bound ML-DSA key.
// Design: docs/design/pq-identity.md §3 and §5.
package pqbinding

import (
	"bytes"
	"crypto/mldsa"
	"crypto/mlkem"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
)

const (
	// Label names the binding format. It is the first field of the signed content.
	Label = "skywire-pq-binding-v2"
	// IDLabel is the domain label hashed into an ID (docs/design/pq-identity.md §3).
	IDLabel = "skywire-id-v1"
	// KeyTypeMLKEM768MLDSA65 is the key type byte for secp256k1 with ML-KEM-768 and ML-DSA-65.
	KeyTypeMLKEM768MLDSA65 byte = 1

	// MLKEMKeySize is the size of an ML-KEM-768 encapsulation key.
	MLKEMKeySize = mlkem.EncapsulationKeySize768
	// MLDSAKeySize is the size of an ML-DSA-65 public key (FIPS 204, Table 2).
	MLDSAKeySize = 1952
	// MLDSASignatureSize is the size of an ML-DSA-65 signature (FIPS 204, Table 2).
	MLDSASignatureSize = mldsa.MLDSA65SignatureSize
)

var (
	// ErrLabel is returned for a binding with an unknown label.
	ErrLabel = errors.New("pq binding has an unknown label")
	// ErrKeySize is returned for a binding whose keys have the wrong size.
	ErrKeySize = errors.New("pq binding key has the wrong size")
	// ErrSignature is returned when the secp256k1 signature does not match.
	ErrSignature = errors.New("pq binding signature does not match its public key")
	// ErrMLDSASignature is returned when the ML-DSA self-signature is missing
	// or does not match the bound ML-DSA key.
	ErrMLDSASignature = errors.New("pq binding ML-DSA signature does not match its ML-DSA key")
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

// Binding is a signed record binding PQ keys to a secp256k1 key. Its content
// holds no time or counter, so the same seeds always give the same content.
type Binding struct {
	Label          string        `json:"label"`
	PK             cipher.PubKey `json:"pk"`
	MLKEMKey       []byte        `json:"mlkem768_key"`
	MLDSAKey       []byte        `json:"mldsa65_key"`
	RecoveryDigest Digest        `json:"recovery_digest"`
	Signature      cipher.Sig    `json:"signature"`
	// MLDSASignature is made with the bound ML-DSA key over the same content,
	// proving the node holds that key.
	MLDSASignature []byte `json:"mldsa65_signature"`
}

// Unsigned returns a binding with its content set and no signatures. Its
// ContentHash and the rebind message for it can be computed without the
// secp256k1 key.
func Unsigned(pk cipher.PubKey, mlkemKey, mldsaKey []byte, recoveryDigest Digest) *Binding {
	return &Binding{
		Label:          Label,
		PK:             pk,
		MLKEMKey:       bytes.Clone(mlkemKey),
		MLDSAKey:       bytes.Clone(mldsaKey),
		RecoveryDigest: recoveryDigest,
	}
}

// New builds a binding for sk's public key and signs it with sk and with dsa,
// the ML-DSA key it binds.
func New(sk cipher.SecKey, dsa *mldsa.PrivateKey, mlkemKey []byte, recoveryDigest Digest) (*Binding, error) {
	pk, err := sk.PubKey()
	if err != nil {
		return nil, err
	}
	b := Unsigned(pk, mlkemKey, dsa.PublicKey().Bytes(), recoveryDigest)
	if err := b.checkFields(); err != nil {
		return nil, err
	}
	content := b.signedBytes()
	if b.Signature, err = cipher.SignPayload(content, sk); err != nil {
		return nil, err
	}
	if b.MLDSASignature, err = dsa.SignDeterministic(content, &mldsa.Options{Context: Label}); err != nil {
		return nil, err
	}
	return b, nil
}

// signedBytes is the fixed-layout content both signatures cover: the label,
// the secp256k1 key, both PQ keys and the recovery digest. Every field has a
// fixed length for the label, so the layout is unambiguous.
func (b *Binding) signedBytes() []byte {
	out := make([]byte, 0, len(b.Label)+len(b.PK)+len(b.MLKEMKey)+len(b.MLDSAKey)+len(b.RecoveryDigest))
	out = append(out, b.Label...)
	out = append(out, b.PK[:]...)
	out = append(out, b.MLKEMKey...)
	out = append(out, b.MLDSAKey...)
	return append(out, b.RecoveryDigest[:]...)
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

// Verify checks the label, the key sizes, the secp256k1 signature and the
// ML-DSA self-signature.
func (b *Binding) Verify() error {
	if err := b.checkFields(); err != nil {
		return err
	}
	content := b.signedBytes()
	if err := cipher.VerifyPubKeySignedPayload(b.PK, b.Signature, content); err != nil {
		return fmt.Errorf("%w: %w", ErrSignature, err)
	}
	if err := mldsaVerify(b.MLDSAKey, content, b.MLDSASignature, Label); err != nil {
		return fmt.Errorf("%w: %w", ErrMLDSASignature, err)
	}
	return nil
}

func mldsaVerify(key, message, sig []byte, context string) error {
	if len(sig) != MLDSASignatureSize {
		return fmt.Errorf("signature is %d bytes, want %d", len(sig), MLDSASignatureSize)
	}
	pub, err := mldsa.NewPublicKey(mldsa.MLDSA65(), key)
	if err != nil {
		return err
	}
	return mldsa.Verify(pub, message, sig, &mldsa.Options{Context: context})
}

// SameContent reports whether b and other bind the same keys and recovery
// digest. Signatures are not compared, since both are checked by Verify.
func (b *Binding) SameContent(other *Binding) bool {
	if b == nil || other == nil {
		return b == other
	}
	return bytes.Equal(b.signedBytes(), other.signedBytes())
}

// ContentHash is the SHA-256 of the signed content. A rebind names the binding
// it replaces by this hash.
func (b *Binding) ContentHash() Digest {
	return sha256.Sum256(b.signedBytes())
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
