// Package noise pkg/dmsg/noise/pqhybrid.go c1-net-dmsg
//
// ML-KEM-768 hybrid crypto for Noise_KK, stdlib only, without handshake wiring. See
// docs/design/pq-hybrid-noise-handshake.md.
package noise

import (
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/sha256"
	"fmt"
)

const (
	// pqSharedKeySize is the ML-KEM-768 shared-secret length (bytes).
	pqSharedKeySize = mlkem.SharedKeySize // 32
	// pqPublicKeySize is the wire size of the ML-KEM-768 encapsulation key
	// sent in handshake message 1's payload.
	pqPublicKeySize = mlkem.EncapsulationKeySize768 // 1184
	// pqCiphertextSize is the wire size of the ML-KEM-768 ciphertext sent in
	// handshake message 2's payload.
	pqCiphertextSize = mlkem.CiphertextSize768 // 1088
	// pqHybridInfo domain-separates the hybrid KDF so its output can never
	// collide with any other use of the same inputs.
	pqHybridInfo = "skywire-pq-hybrid-v1"
)

// pqInitiator holds an initiator's ephemeral ML-KEM-768 keys. A fresh one per handshake gives
// forward secrecy.
type pqInitiator struct {
	dk        *mlkem.DecapsulationKey768
	PublicKey []byte // wire: handshake msg-1 payload (pqPublicKeySize bytes)
}

// newPQInitiator generates a fresh ephemeral ML-KEM-768 keypair.
func newPQInitiator() (*pqInitiator, error) {
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, fmt.Errorf("pq: ml-kem keygen: %w", err)
	}
	return &pqInitiator{dk: dk, PublicKey: dk.EncapsulationKey().Bytes()}, nil
}

// pqEncapsulate is the responder side. It turns the initiator's public key into the msg-2
// ciphertext and the shared secret.
func pqEncapsulate(initiatorPublicKey []byte) (ciphertext, sharedSecret []byte, err error) {
	if len(initiatorPublicKey) != pqPublicKeySize {
		return nil, nil, fmt.Errorf("pq: bad ml-kem public key size %d (want %d)", len(initiatorPublicKey), pqPublicKeySize)
	}
	ek, err := mlkem.NewEncapsulationKey768(initiatorPublicKey)
	if err != nil {
		return nil, nil, fmt.Errorf("pq: parse peer ml-kem key: %w", err)
	}
	sharedSecret, ciphertext = ek.Encapsulate()
	return ciphertext, sharedSecret, nil
}

// decapsulate recovers the secret on the initiator. A tampered ciphertext of the right size
// gives a different secret, not an error, and the AEAD tag then fails.
func (k *pqInitiator) decapsulate(ciphertext []byte) (sharedSecret []byte, err error) {
	if len(ciphertext) != pqCiphertextSize {
		return nil, fmt.Errorf("pq: bad ml-kem ciphertext size %d (want %d)", len(ciphertext), pqCiphertextSize)
	}
	sharedSecret, err = k.dk.Decapsulate(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("pq: ml-kem decapsulate: %w", err)
	}
	return sharedSecret, nil
}

// combineHybridKey mixes the Noise key and ML-KEM secret, bound to the transcript hash, into
// keyLen bytes. Both must be broken to break it.
func combineHybridKey(classicalKey, pqSharedSecret, transcriptHash []byte, keyLen int) ([]byte, error) { //nolint:unparam // keyLen is the HKDF output length, kept explicit though currently always the 32-byte cipher key
	if len(pqSharedSecret) != pqSharedKeySize {
		return nil, fmt.Errorf("pq: unexpected ml-kem shared-secret size %d (want %d)", len(pqSharedSecret), pqSharedKeySize)
	}
	if len(classicalKey) == 0 {
		return nil, fmt.Errorf("pq: empty classical key")
	}
	// IKM = classical || pq. Both must contribute; concatenation under HKDF's
	// extract step binds them so neither alone determines the output.
	ikm := make([]byte, 0, len(classicalKey)+len(pqSharedSecret))
	ikm = append(ikm, classicalKey...)
	ikm = append(ikm, pqSharedSecret...)
	out, err := hkdf.Key(sha256.New, ikm, transcriptHash, pqHybridInfo, keyLen)
	if err != nil {
		return nil, fmt.Errorf("pq: hkdf: %w", err)
	}
	return out, nil
}
