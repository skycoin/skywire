// Package pqbinding pkg/pqbinding/pqbinding.go c0-com-crypto
//
// A binding ties a post-quantum identity to a secp256k1 key: the ML-KEM-768
// encapsulation key, the ML-DSA-65 public key and the commitment to an offline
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
	Label = "skywire-pq-binding-v3"
	// LabelV2 is the retired format, whose recovery key was ML-DSA-65.
	// Discovery ignores a binding with this label.
	LabelV2 = "skywire-pq-binding-v2"
	// IDLabel is the domain label hashed into an ID (docs/design/pq-identity.md §3).
	IDLabel = "skywire-id-v2"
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
	// ErrRecoveryAlgorithm is returned for a recovery algorithm this build
	// does not know.
	ErrRecoveryAlgorithm = errors.New("pq binding recovery algorithm is unknown")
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

// ID names a node by the hash of its inception binding, the first one
// recorded for its key (docs/design/pq-identity.md §3). It stays the same
// across rebinds. It is not used as an address yet.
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
	Label    string        `json:"label"`
	PK       cipher.PubKey `json:"pk"`
	MLKEMKey []byte        `json:"mlkem768_key"`
	MLDSAKey []byte        `json:"mldsa65_key"`
	// RecoveryAlgorithm and RecoveryDigest commit to the recovery key. A
	// binding parsed by a build that predates the algorithm byte ignores it.
	RecoveryAlgorithm RecoveryAlgorithm `json:"recovery_algorithm"`
	RecoveryDigest    Digest            `json:"recovery_digest"`
	Signature         cipher.Sig        `json:"signature"`
	// MLDSASignature is made with the bound ML-DSA key over the same content,
	// proving the node holds that key.
	MLDSASignature []byte `json:"mldsa65_signature"`
}

// Unsigned returns a binding with its content set and no signatures. Its
// ContentHash and the rebind message for it can be computed without the
// secp256k1 key.
func Unsigned(pk cipher.PubKey, mlkemKey, mldsaKey []byte, recovery RecoveryCommitment) *Binding {
	return &Binding{
		Label:             Label,
		PK:                pk,
		MLKEMKey:          bytes.Clone(mlkemKey),
		MLDSAKey:          bytes.Clone(mldsaKey),
		RecoveryAlgorithm: recovery.Algorithm,
		RecoveryDigest:    recovery.Digest,
	}
}

// New builds a binding for sk's public key and signs it with sk and with dsa,
// the ML-DSA key it binds.
func New(sk cipher.SecKey, dsa *mldsa.PrivateKey, mlkemKey []byte, recovery RecoveryCommitment) (*Binding, error) {
	pk, err := sk.PubKey()
	if err != nil {
		return nil, err
	}
	b := Unsigned(pk, mlkemKey, dsa.PublicKey().Bytes(), recovery)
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

// Recovery returns the recovery commitment of the binding.
func (b *Binding) Recovery() RecoveryCommitment {
	return RecoveryCommitment{Algorithm: b.RecoveryAlgorithm, Digest: b.RecoveryDigest}
}

// signedSize is the length of signedBytes for a binding with keys of the right size.
const signedSize = len(Label) + len(cipher.PubKey{}) + MLKEMKeySize + MLDSAKeySize + 1 + len(Digest{})

// signedBytes is the fixed-layout content both signatures cover: the label,
// the secp256k1 key, both PQ keys, the recovery algorithm byte and the
// recovery digest. Every field has a fixed length for the label, so the
// layout is unambiguous.
func (b *Binding) signedBytes() []byte {
	out := make([]byte, 0, signedSize)
	out = append(out, b.Label...)
	out = append(out, b.PK[:]...)
	out = append(out, b.MLKEMKey...)
	out = append(out, b.MLDSAKey...)
	out = append(out, byte(b.RecoveryAlgorithm))
	return append(out, b.RecoveryDigest[:]...)
}

func (b *Binding) checkFields() error {
	if b.Label != Label {
		return ErrLabel
	}
	if len(b.MLKEMKey) != MLKEMKeySize || len(b.MLDSAKey) != MLDSAKeySize {
		return ErrKeySize
	}
	if !b.RecoveryAlgorithm.known() {
		return ErrRecoveryAlgorithm
	}
	if _, err := mlkem.NewEncapsulationKey768(b.MLKEMKey); err != nil {
		return fmt.Errorf("pq binding ML-KEM key: %w", err)
	}
	return nil
}

// Verify checks the label, the key sizes, the recovery algorithm, the
// secp256k1 signature and the ML-DSA self-signature.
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
// commitment. Signatures are not compared, since both are checked by Verify.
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

// ID returns the ID of a node whose inception binding is b: the hash of the
// ID label, the key type byte and b's signed content. Only the inception
// binding gives the node's ID. Chain.ID finds it for a rebound key.
func (b *Binding) ID() ID {
	h := sha256.New()
	h.Write([]byte(IDLabel))
	h.Write([]byte{KeyTypeMLKEM768MLDSA65})
	h.Write(b.signedBytes())
	var id ID
	h.Sum(id[:0])
	return id
}
