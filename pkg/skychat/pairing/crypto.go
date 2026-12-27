// Package pairing pkg/skychat/pairing/crypto.go c3-app-chat
//
// Body encryption for chat pair feeds with ChaCha20-Poly1305, so breaching the feed
// allowlist does not expose content. Paths stay plaintext, and the static key is fallback.
package pairing

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/skycoin/skywire/pkg/cipher"
)

// pairKey is the symmetric key used for one chat pair.
type pairKey []byte

// derivePairKey returns the ECDH symmetric key for (mySK, peerPK). The peer computes the
// same key from its own SK and our PK.
func derivePairKey(mySK cipher.SecKey, peerPK cipher.PubKey) (pairKey, error) {
	key, err := skycipher.ECDH(skycipher.PubKey(peerPK), skycipher.SecKey(mySK))
	if err != nil {
		return nil, fmt.Errorf("pairing: derive ECDH key: %w", err)
	}
	if len(key) != chacha20poly1305.KeySize {
		// skycoin/cipher.ECDH returns SHA256 → 32 bytes; this branch
		// only triggers if the upstream changed the digest length.
		return nil, fmt.Errorf("pairing: ECDH key length %d != %d",
			len(key), chacha20poly1305.KeySize)
	}
	return key, nil
}

// sealMessage encrypts plaintext under key with a fresh random nonce. The output is the
// 12-byte nonce, then the ChaCha20-Poly1305 ciphertext and 16-byte tag.
func sealMessage(key pairKey, plaintext []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("pairing: aead init: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("pairing: nonce: %w", err)
	}
	// Allocate output as [nonce | ciphertext+tag] in one slice so
	// the caller can publish it directly without further copies.
	out := make([]byte, len(nonce), len(nonce)+len(plaintext)+aead.Overhead())
	copy(out, nonce)
	out = aead.Seal(out, nonce, plaintext, nil)
	return out, nil
}

// errCipherShort means a leaf is shorter than nonce plus tag, so it is malformed or a
// plaintext leaf from an old peer, which is no longer accepted.
var errCipherShort = errors.New("pairing: ciphertext too short")

// openMessage decrypts a blob made by sealMessage. It errors on a tag mismatch so callers
// drop the leaf rather than show garbage.
func openMessage(key pairKey, sealed []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("pairing: aead init: %w", err)
	}
	if len(sealed) < aead.NonceSize()+aead.Overhead() {
		return nil, errCipherShort
	}
	nonce := sealed[:aead.NonceSize()]
	ct := sealed[aead.NonceSize():]
	pt, err := aead.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, fmt.Errorf("pairing: open: %w", err)
	}
	return pt, nil
}

// envelopeMagic prefixes every epoch-sealed leaf. Legacy leaves start with a random nonce,
// so the magic tells the formats apart without breaking published leaves.
var envelopeMagic = [4]byte{'S', 'K', 'P', '1'}

// messageEnvelope is the wire form written after envelopeMagic. The epoch ID is in the
// clear because the receiver needs it to pick a key.
type messageEnvelope struct {
	// Epoch identifies the (my ratchet, peer ratchet) pair whose key
	// sealed Body.
	Epoch string `json:"e"`

	// Body is [12-byte nonce | ChaCha20-Poly1305 ct+tag], the same
	// layout sealMessage has always produced.
	Body []byte `json:"b"`
}

// sealEnvelope seals plaintext under an epoch key and tags the result
// with that epoch's ID.
func sealEnvelope(id EpochID, key pairKey, plaintext []byte) ([]byte, error) {
	body, err := sealMessage(key, plaintext)
	if err != nil {
		return nil, err
	}
	blob, err := json.Marshal(messageEnvelope{Epoch: id.String(), Body: body})
	if err != nil {
		return nil, fmt.Errorf("pairing: envelope: marshal: %w", err)
	}
	out := make([]byte, 0, len(envelopeMagic)+len(blob))
	out = append(out, envelopeMagic[:]...)
	return append(out, blob...), nil
}

// parseEnvelope splits a leaf into epoch tag and sealed body. ok=false means a legacy
// leaf, which the caller opens with the static pair key.
func parseEnvelope(leaf []byte) (EpochID, []byte, bool) {
	if len(leaf) < len(envelopeMagic) || [4]byte(leaf[:4]) != envelopeMagic {
		return EpochID{}, nil, false
	}
	var env messageEnvelope
	if err := json.Unmarshal(leaf[len(envelopeMagic):], &env); err != nil {
		return EpochID{}, nil, false
	}
	id, err := parseEpochID(env.Epoch)
	if err != nil {
		return EpochID{}, nil, false
	}
	return id, env.Body, true
}

// parseEpochID decodes the hex form EpochID.String produces.
func parseEpochID(s string) (EpochID, error) {
	var id EpochID
	if len(s) != EpochIDLen*2 {
		return id, fmt.Errorf("pairing: epoch id %q: want %d hex chars", s, EpochIDLen*2)
	}
	for i := range EpochIDLen {
		hi, err := hexNibble(s[i*2])
		if err != nil {
			return EpochID{}, err
		}
		lo, err := hexNibble(s[i*2+1])
		if err != nil {
			return EpochID{}, err
		}
		id[i] = hi<<4 | lo
	}
	return id, nil
}

func hexNibble(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, fmt.Errorf("pairing: epoch id: invalid hex byte %q", string(c))
}
