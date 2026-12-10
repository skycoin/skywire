// Package pqbinding pkg/pqbinding/rebind.go c0-com-crypto
//
// A rebind replaces a key's binding through its recovery key, as KERI
// pre-rotation does (docs/design/pq-identity.md §5).
package pqbinding

import (
	"crypto/mldsa"
	"errors"
	"fmt"
)

// RebindLabel is the domain label of the message a recovery key signs.
const RebindLabel = "skywire-pq-rebind-v1"

var (
	// ErrRebindStale is returned when a rebind does not name the current
	// binding, as a replay or the loser of two concurrent rebinds does.
	ErrRebindStale = errors.New("pq rebind does not replace the current binding")
	// ErrRebindRecoveryKey is returned when the revealed recovery key does not
	// hash to the digest the current binding commits to.
	ErrRebindRecoveryKey = errors.New("pq rebind recovery key does not match the current binding's recovery digest")
	// ErrRebindRecoveryReused is returned when the new binding commits to the
	// recovery key the rebind reveals.
	ErrRebindRecoveryReused = errors.New("pq rebind must commit to a fresh recovery key")
	// ErrRebindSignature is returned when the recovery signature does not verify.
	ErrRebindSignature = errors.New("pq rebind recovery signature does not verify")
	// ErrRebindPK is returned when the new binding is for another secp256k1 key.
	ErrRebindPK = errors.New("pq rebind binding is for another public key")
)

// Rebind carries a new binding and the recovery key that authorizes it.
type Rebind struct {
	// Binding is the new binding. It commits to a fresh recovery digest.
	Binding *Binding `json:"binding"`
	// Replaced is the ContentHash of the binding this one replaces.
	Replaced Digest `json:"replaced"`
	// RecoveryKey is the ML-DSA-65 public key the replaced binding committed to.
	RecoveryKey []byte `json:"recovery_mldsa65_key"`
	// RecoverySignature is made by RecoveryKey over RebindMessage.
	RecoverySignature []byte `json:"recovery_signature"`
}

// RebindMessage is what the recovery key signs: RebindLabel, the hash of the
// replaced binding and the signed content of the next binding.
func RebindMessage(replaced Digest, next *Binding) []byte {
	content := next.signedBytes()
	out := make([]byte, 0, len(RebindLabel)+len(replaced)+len(content))
	out = append(out, RebindLabel...)
	out = append(out, replaced[:]...)
	return append(out, content...)
}

// RebindSign signs the replacement of current by next with recovery. next
// needs no signatures yet: only its content is covered.
func RebindSign(recovery *mldsa.PrivateKey, current, next *Binding) (*Rebind, error) {
	replaced := current.ContentHash()
	sig, err := recovery.SignDeterministic(RebindMessage(replaced, next), &mldsa.Options{Context: RebindLabel})
	if err != nil {
		return nil, err
	}
	return &Rebind{
		Binding:           next,
		Replaced:          replaced,
		RecoveryKey:       recovery.PublicKey().Bytes(),
		RecoverySignature: sig,
	}, nil
}

// Verify checks that r may replace current: it names current, its recovery key
// is the one current commits to, the new binding commits to a fresh one, and
// every signature holds.
func (r *Rebind) Verify(current *Binding) error {
	if r.Binding == nil || current == nil {
		return ErrRebindStale
	}
	if r.Binding.PK != current.PK {
		return ErrRebindPK
	}
	if r.Replaced != current.ContentHash() {
		return ErrRebindStale
	}
	if RecoveryDigestOf(r.RecoveryKey) != current.RecoveryDigest {
		return ErrRebindRecoveryKey
	}
	if r.Binding.RecoveryDigest == current.RecoveryDigest {
		return ErrRebindRecoveryReused
	}
	if err := r.Binding.Verify(); err != nil {
		return err
	}
	if err := mldsaVerify(r.RecoveryKey, RebindMessage(r.Replaced, r.Binding), r.RecoverySignature, RebindLabel); err != nil {
		return fmt.Errorf("%w: %w", ErrRebindSignature, err)
	}
	return nil
}
