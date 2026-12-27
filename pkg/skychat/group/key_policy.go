// Package group pkg/skychat/group/key_policy.go c3-app-chat
//
// Rotates group keys on age or message volume, not just eviction. Only admins do it, each
// with a PK-derived jitter so they rarely collide.
package group

import (
	"crypto/sha256"
	"encoding/binary"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

const (
	// DefaultKeyMaxAge limits what a stolen key opens, while a weekend away stays within
	// KeyRing (maxKeyRing = 32 epochs, about 7 months).
	DefaultKeyMaxAge = 7 * 24 * time.Hour

	// DefaultKeyMaxMessages bounds how many messages one key opens. It is far below any
	// AES-GCM nonce collision concern (about 2^32).
	DefaultKeyMaxMessages = 4096

	// rotationJitterWindow spreads the age threshold so co-admins do not rotate on one tick.
	rotationJitterWindow = DefaultKeyMaxAge / 4
)

// RotationReason names why a key came due, for logs and for the
// operator-facing status the UI shows. Empty means not due.
type RotationReason string

const (
	// RotationReasonAge means the current key has been current longer
	// than DefaultKeyMaxAge (plus this visor's jitter).
	RotationReasonAge RotationReason = "age"

	// RotationReasonVolume means the current key has sealed more than
	// DefaultKeyMaxMessages messages.
	RotationReasonVolume RotationReason = "volume"
)

// rotationJitter is this visor's offset in [0, rotationJitterWindow). It derives from the
// PK so it stays stable across restarts.
func rotationJitter(pk cipher.PubKey) time.Duration {
	if rotationJitterWindow <= 0 {
		return 0
	}
	sum := sha256.Sum256(pk[:])
	n := binary.BigEndian.Uint64(sum[:8])
	return time.Duration(n % uint64(rotationJitterWindow)) //nolint:gosec // modulo of a positive constant
}

// keyRotationDue reports whether admin myPK should replace the key, and why. A zero
// issuedAt is an old record and is due on age.
func keyRotationDue(myPK cipher.PubKey, issuedAt time.Time, sealed uint64, now time.Time) (RotationReason, bool) {
	if sealed >= DefaultKeyMaxMessages {
		return RotationReasonVolume, true
	}
	if issuedAt.IsZero() {
		return RotationReasonAge, true
	}
	if now.Sub(issuedAt.UTC()) >= DefaultKeyMaxAge+rotationJitter(myPK) {
		return RotationReasonAge, true
	}
	return "", false
}

// MessagesSealed returns the messages published under the current key.
func (s *Session) MessagesSealed() uint64 { return s.msgsSealed.Load() }

// KeyRotationDue reports whether to rotate, and why. It is false for plaintext groups and
// non-admins, whose leaves others would reject.
func (s *Session) KeyRotationDue(now time.Time) (RotationReason, bool) {
	s.membersMu.RLock()
	encrypted := s.cfg.Record.Encrypted()
	admin := s.cfg.Record.AdministeredBy(s.cfg.MyPK)
	issuedAt := s.cfg.Record.KeyIssuedAt
	myPK := s.cfg.MyPK
	s.membersMu.RUnlock()
	if !encrypted || !admin {
		return "", false
	}
	return keyRotationDue(myPK, issuedAt, s.msgsSealed.Load(), now)
}

// rotateDueKeys re-keys live sessions whose key is due, from the reconnect loop. It is
// best-effort, and failures retry next tick.
func (m *Manager) rotateDueKeys(now time.Time) {
	records, err := m.store.List()
	if err != nil {
		return
	}
	for _, r := range records {
		if r.Status != StatusActive || !r.Encrypted() || !r.AdministeredBy(m.myPK) {
			continue
		}
		m.mu.RLock()
		sess, live := m.sessions[r.ID]
		m.mu.RUnlock()
		if !live {
			continue
		}
		reason, due := sess.KeyRotationDue(now)
		if !due {
			continue
		}
		// Recipients come from the persisted roster, since cfg.Record.Members is a create-time
		// snapshot (see RotateKeyFor).
		epoch, rotErr := sess.RotateKeyFor(m.keyRecipients(r))
		if rotErr != nil {
			m.log.WithError(rotErr).WithField("id", r.ID).WithField("reason", string(reason)).
				Debug("group: scheduled key rotation failed; will retry on the next tick")
			continue
		}
		m.log.WithField("id", r.ID).WithField("epoch", epoch).WithField("reason", string(reason)).
			Info("group: rotated the group key on schedule")
	}
}
