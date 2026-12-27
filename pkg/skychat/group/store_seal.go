// Package group pkg/skychat/group/store_seal.go c3-app-chat
//
// Seals group keys at rest with a key derived from the visor SK, with ChaCha20-Poly1305 and
// AAD binding the slot. Anyone who also holds the config file can open them.
package group

import (
	stdcipher "crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"

	"github.com/skycoin/skywire/pkg/cipher"
)

// storeSealInfo is the versioned HKDF info string.
const storeSealInfo = "skychat:group-store-seal:v1"

// ErrStoreSealKeyRequired is returned by OpenStore for a zero secret key, rather than
// silently writing plaintext keys.
var ErrStoreSealKeyRequired = errors.New("group: store: a visor secret key is required to seal group keys at rest")

// recordSealer seals and opens the key material in a Record.
type recordSealer struct {
	aead stdcipher.AEAD
}

// newRecordSealer derives the at-rest key from the visor SK deterministically, so a
// groups.db from another visor cannot be opened.
func newRecordSealer(sk cipher.SecKey) (*recordSealer, error) {
	if sk == (cipher.SecKey{}) {
		return nil, ErrStoreSealKeyRequired
	}
	key := make([]byte, chacha20poly1305.KeySize)
	kdf := hkdf.New(sha256.New, sk[:], nil, []byte(storeSealInfo))
	if _, err := kdf.Read(key); err != nil {
		return nil, fmt.Errorf("group: store: derive seal key: %w", err)
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("group: store: aead init: %w", err)
	}
	return &recordSealer{aead: aead}, nil
}

// seal returns [nonce | ct+tag] over plain, authenticated with aad.
func (s *recordSealer) seal(plain, aad []byte) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("group: store: seal nonce: %w", err)
	}
	out := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+len(plain)+s.aead.Overhead())
	copy(out, nonce)
	return s.aead.Seal(out, nonce, plain, aad), nil
}

// open decrypts a sealed blob. It fails for another visor's file, tampering or a moved blob.
func (s *recordSealer) open(sealed, aad []byte) ([]byte, error) {
	if len(sealed) < s.aead.NonceSize()+s.aead.Overhead() {
		return nil, errors.New("group: store: sealed key blob too short")
	}
	pt, err := s.aead.Open(nil, sealed[:s.aead.NonceSize()], sealed[s.aead.NonceSize():], aad)
	if err != nil {
		return nil, fmt.Errorf("group: store: open sealed key: %w", err)
	}
	return pt, nil
}

// sealAAD binds a blob to its slot: the group it belongs to, and for a
// ring entry, which epoch.
func sealAAD(groupID string, epoch uint64, current bool) []byte {
	if current {
		return []byte("cur|" + groupID)
	}
	return []byte("ring|" + groupID + "|" + strconv.FormatUint(epoch, 10))
}

// encodeRecord is the ONLY way a record is turned into stored bytes, which guarantees that
// no plaintext key reaches disk.
func (s *Store) encodeRecord(r Record) ([]byte, error) {
	if s.sealer == nil {
		// Only reachable if a Store was constructed without OpenStore.
		return nil, ErrStoreSealKeyRequired
	}
	if len(r.AESKey) > 0 {
		sealed, err := s.sealer.seal(r.AESKey, sealAAD(r.ID, r.KeyEpoch, true))
		if err != nil {
			return nil, err
		}
		r.AESKeySealed = sealed
		r.AESKey = nil
	}
	if len(r.KeyRing) > 0 {
		ring := make([]GroupKey, len(r.KeyRing))
		for i, k := range r.KeyRing {
			ring[i] = GroupKey{Epoch: k.Epoch, AddedAt: k.AddedAt, Sealed: k.Sealed}
			if len(k.Key) == 0 {
				continue
			}
			sealed, err := s.sealer.seal(k.Key, sealAAD(r.ID, k.Epoch, false))
			if err != nil {
				return nil, err
			}
			ring[i].Sealed = sealed
		}
		r.KeyRing = ring
	}
	return json.Marshal(&r)
}

// decodeRecord unmarshals a record and its keys. Legacy plaintext is accepted, and a blob
// that will not open is not fatal. The caller logs it.
func (s *Store) decodeRecord(raw []byte, out *Record) error {
	var r Record
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	if s.sealer == nil {
		return ErrStoreSealKeyRequired
	}
	var firstErr error
	if len(r.AESKeySealed) > 0 {
		plain, err := s.sealer.open(r.AESKeySealed, sealAAD(r.ID, r.KeyEpoch, true))
		if err != nil {
			firstErr = err
		} else {
			r.AESKey = plain
		}
		r.AESKeySealed = nil
	}
	for i, k := range r.KeyRing {
		if len(k.Sealed) == 0 {
			continue
		}
		plain, err := s.sealer.open(k.Sealed, sealAAD(r.ID, k.Epoch, false))
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		r.KeyRing[i].Key = plain
		r.KeyRing[i].Sealed = nil
	}
	*out = r
	return firstErr
}

// hasPlaintextKeys reports whether a record still carries key material in
// the clear — the migration predicate.
func hasPlaintextKeys(r Record) bool {
	if len(r.AESKey) > 0 && len(r.AESKeySealed) == 0 {
		return true
	}
	for _, k := range r.KeyRing {
		if len(k.Key) > 0 && len(k.Sealed) == 0 {
			return true
		}
	}
	return false
}
