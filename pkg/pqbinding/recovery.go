// Package pqbinding pkg/pqbinding/recovery.go c0-com-crypto
//
// The recovery key a binding commits to. It is SLH-DSA-SHA2-192s (FIPS 205),
// a hash-based scheme, so a break of the lattice schemes the binding uses does
// not break recovery (docs/design/pq-identity.md §5).
package pqbinding

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"fmt"

	"github.com/cloudflare/circl/sign/slhdsa"
)

// RecoveryAlgorithm names the signature scheme of a recovery key. It is the
// byte before the recovery digest in a binding, so the scheme can change later.
type RecoveryAlgorithm byte

const (
	// RecoveryAlgorithmSLHDSASHA2192s is SLH-DSA-SHA2-192s (FIPS 205, Table 2).
	RecoveryAlgorithmSLHDSASHA2192s RecoveryAlgorithm = 1
	// RecoveryAlgorithmMLDSA65 is the ML-DSA-65 recovery key of the retired
	// v2 bindings. No binding may commit to it. It names old recovery seeds.
	RecoveryAlgorithmMLDSA65 RecoveryAlgorithm = 2

	// RecoverySeedSize is the SLH-DSA-SHA2-192s seed: SK.seed, SK.prf and
	// PK.seed of 24 bytes each (FIPS 205, Algorithm 21).
	RecoverySeedSize = 72
	// RecoveryKeySize is the SLH-DSA-SHA2-192s public key size (FIPS 205, Table 2).
	RecoveryKeySize = 48
	// RecoverySignatureSize is the SLH-DSA-SHA2-192s signature size (FIPS 205, Table 2).
	RecoverySignatureSize = 16224
)

func (a RecoveryAlgorithm) known() bool { return a == RecoveryAlgorithmSLHDSASHA2192s }

// String implements fmt.Stringer.
func (a RecoveryAlgorithm) String() string {
	switch a {
	case RecoveryAlgorithmSLHDSASHA2192s:
		return "SLH-DSA-SHA2-192s"
	case RecoveryAlgorithmMLDSA65:
		return "ML-DSA-65"
	}
	return fmt.Sprintf("unknown recovery algorithm %d", byte(a))
}

// RecoveryCommitment is what a binding publishes about its recovery key: the
// algorithm and the digest of the public key. The key itself stays hidden
// until a rebind reveals it.
type RecoveryCommitment struct {
	Algorithm RecoveryAlgorithm
	Digest    Digest
}

// RecoveryDigestOf returns the digest of a recovery public key: SHA-256 of
// the algorithm byte and the key.
func RecoveryDigestOf(alg RecoveryAlgorithm, recoveryKey []byte) Digest {
	h := sha256.New()
	h.Write([]byte{byte(alg)})
	h.Write(recoveryKey)
	var d Digest
	h.Sum(d[:0])
	return d
}

// RecoveryKey is an SLH-DSA-SHA2-192s private key.
type RecoveryKey struct {
	priv slhdsa.PrivateKey
	pub  []byte
}

// RecoverySeedGenerate returns a fresh random recovery seed.
func RecoverySeedGenerate() ([]byte, error) {
	seed := make([]byte, RecoverySeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	return seed, nil
}

// RecoveryKeyFromSeed derives the recovery key of a seed made by
// RecoverySeedGenerate. The same seed always gives the same key.
func RecoveryKeyFromSeed(seed []byte) (*RecoveryKey, error) {
	if len(seed) != RecoverySeedSize {
		return nil, fmt.Errorf("recovery seed is %d bytes, want %d", len(seed), RecoverySeedSize)
	}
	pub, priv, err := slhdsa.GenerateKey(bytes.NewReader(seed), slhdsa.SHA2_192s)
	if err != nil {
		return nil, err
	}
	pubBytes, err := pub.MarshalBinary()
	if err != nil {
		return nil, err
	}
	return &RecoveryKey{priv: priv, pub: pubBytes}, nil
}

// PublicKey returns the public key, which a rebind reveals.
func (k *RecoveryKey) PublicKey() []byte { return bytes.Clone(k.pub) }

// Commitment returns the commitment a binding makes to this key.
func (k *RecoveryKey) Commitment() RecoveryCommitment {
	return RecoveryCommitment{
		Algorithm: RecoveryAlgorithmSLHDSASHA2192s,
		Digest:    RecoveryDigestOf(RecoveryAlgorithmSLHDSASHA2192s, k.pub),
	}
}

func (k *RecoveryKey) sign(message []byte, context string) ([]byte, error) {
	return slhdsa.SignDeterministic(&k.priv, slhdsa.NewMessage(message), []byte(context))
}

// recoveryVerify checks a recovery signature made with the scheme alg names.
func recoveryVerify(alg RecoveryAlgorithm, key, message, sig []byte, context string) error {
	if !alg.known() {
		return ErrRecoveryAlgorithm
	}
	if len(key) != RecoveryKeySize {
		return fmt.Errorf("recovery key is %d bytes, want %d", len(key), RecoveryKeySize)
	}
	if len(sig) != RecoverySignatureSize {
		return fmt.Errorf("signature is %d bytes, want %d", len(sig), RecoverySignatureSize)
	}
	var pub slhdsa.PublicKey
	pub.ID = slhdsa.SHA2_192s
	if err := pub.UnmarshalBinary(key); err != nil {
		return err
	}
	if !slhdsa.Verify(&pub, slhdsa.NewMessage(message), sig, []byte(context)) {
		return fmt.Errorf("SLH-DSA signature does not verify")
	}
	return nil
}
