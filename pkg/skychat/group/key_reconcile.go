// Package group pkg/skychat/group/key_reconcile.go c3-app-chat
//
// The session half of key rotation, emitting and applying keys/<seq> leaves. It needs a
// live publisher, unlike keyrotate.go.
package group

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// SetKeyChangeHandler sets the callback that persists new key state. Without saving, a
// restart would leave only the old key.
func (s *Session) SetKeyChangeHandler(f func(KeyState)) {
	s.membersMu.Lock()
	s.onKeyChange = f
	s.membersMu.Unlock()
}

// KeyEpoch returns the current encryption key's epoch, zero for plaintext or the
// create-time key.
func (s *Session) KeyEpoch() uint64 {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return s.cfg.Record.KeyEpoch
}

// encryptionKeyLocked returns the key to seal outgoing bodies with.
// Caller holds membersMu.
func (s *Session) encryptionKeyLocked() []byte {
	return s.cfg.Record.AESKey
}

// decryptionKeys snapshots every key this session can try, current first.
func (s *Session) decryptionKeys() [][]byte {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return s.cfg.Record.DecryptionKeys()
}

// RotateKeyFor mints, publishes and installs a new key and returns its epoch. Remove the
// evicted PK from the roster first and pass recipients from the Manager.
func (s *Session) RotateKeyFor(recipients []cipher.PubKey) (uint64, error) {
	return s.rotateKeyAt(recipients, time.Now().UTC())
}

func (s *Session) rotateKeyAt(recipients []cipher.PubKey, at time.Time) (uint64, error) {
	if s == nil || s.pub == nil {
		return 0, errors.New("group: RotateKey: no live publisher")
	}
	// Lock like every Record read, since these value methods copy the whole struct.
	s.membersMu.RLock()
	encrypted := s.cfg.Record.Encrypted()
	s.membersMu.RUnlock()
	if !encrypted {
		return 0, ErrKeyRotationNotEncrypted
	}
	gid, err := uuid.Parse(s.cfg.Record.ID)
	if err != nil {
		return 0, fmt.Errorf("group: RotateKey: group id %q: %w", s.cfg.Record.ID, err)
	}

	s.membersMu.RLock()
	epoch := s.cfg.Record.KeyEpoch + 1
	// Never seal to ourselves or a banned PK, even if the caller's roster lags a ban.
	filtered := make([]cipher.PubKey, 0, len(recipients))
	for _, pk := range recipients {
		if pk == s.cfg.MyPK || pk == (cipher.PubKey{}) || s.isBannedLocked(pk) {
			continue
		}
		filtered = append(filtered, pk)
	}
	s.membersMu.RUnlock()
	recipients = filtered

	key, err := GenerateAESKey()
	if err != nil {
		return 0, fmt.Errorf("group: RotateKey: %w", err)
	}

	// A group of one has no leaf to publish, but still rotates so the departed member's key
	// is retired.
	if len(recipients) == 0 {
		s.installKeyLocal(epoch, key, at, at)
		s.log.WithField("epoch", epoch).
			Info("group: key rotated with no remaining recipients; new key is local only")
		return epoch, nil
	}

	m, skipped, err := buildKeyMutation(gid, epoch, key, recipients, s.cfg.MySK, at)
	if err != nil {
		return 0, err
	}
	for _, pk := range skipped {
		s.log.WithField("peer", pk.String()).
			Warn("group: RotateKey: could not seal the new key for this member; they will not receive it")
	}
	body, err := MarshalKey(m)
	if err != nil {
		return 0, fmt.Errorf("group: RotateKey: marshal: %w", err)
	}
	path, _ := s.keySeq.next(KeyPathPrefix, false)
	if err := s.pub.Put(path, body); err != nil {
		return 0, fmt.Errorf("group: RotateKey: Put %s: %w", path, err)
	}
	// Install only after the leaf is committed, or we would encrypt under a key nobody else
	// received.
	s.installKeyLocal(epoch, key, m.IssuedAt, at)
	s.noteLocalMutation(familyKey, cipher.PubKey{}, m.IssuedAt)
	s.log.WithField("epoch", epoch).WithField("recipients", len(m.Wraps)).
		Info("group: rotated group key")
	return epoch, nil
}

// installKeyLocal installs a key into the live session + record and fires
// the persistence callback.
func (s *Session) installKeyLocal(epoch uint64, key []byte, issuedAt, at time.Time) {
	s.membersMu.Lock()
	changed := s.cfg.Record.installKey(epoch, key, issuedAt, at)
	st := keyStateOf(s.cfg.Record)
	f := s.onKeyChange
	s.membersMu.Unlock()
	if !changed {
		return
	}
	// Reset the volume count only if the current key changed, or a losing admin's leaf could
	// defer the next rotation forever.
	s.msgsSealed.Store(0)
	if f != nil {
		f(st)
	}
	// The new key may open parked governance leaves.
	s.drainDeferredGossip()
}

// SetGroupKey pushes the Manager's key state onto a live session, after a rotation or the
// admission response. It is idempotent.
func (s *Session) SetGroupKey(st KeyState) {
	if len(st.Key) != 32 {
		return
	}
	s.membersMu.Lock()
	st.applyTo(&s.cfg.Record)
	s.membersMu.Unlock()
	// The joiner's first key may open governance leaves parked before admission.
	s.drainDeferredGossip()
}

// applyKeyLeaf applies a keys/<seq> leaf only if signed, issued by a current admin and
// fresh, or a replay could restore a key an evicted member holds.
func (s *Session) applyKeyLeaf(body []byte) {
	var m KeyMutation
	if err := json.Unmarshal(body, &m); err != nil {
		return
	}
	if m.GroupID.String() != s.cfg.Record.ID {
		return
	}
	if err := VerifyKey(m); err != nil {
		s.log.WithError(err).Debug("group: reconcile: rejecting key rotation with bad signature")
		return
	}

	s.membersMu.Lock()
	if !s.cfg.Record.AdministeredBy(m.IssuerPK) {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).
			Debug("group: reconcile: rejecting key rotation from non-admin issuer")
		return
	}
	wmKey := watermarkKey(familyKey, cipher.PubKey{})
	if ok, why := mutationFresh(s.mutationSeen, wmKey, m.IssuedAt, time.Now().UTC()); !ok {
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).WithField("epoch", m.Epoch).
			WithField("reason", why).
			Debug("group: reconcile: rejecting stale key rotation")
		return
	}
	// Blinded leaves address us by tag, which needs our secret key — see
	// wrapForRecipient. Pre-blinding leaves still match by name.
	wrap, mine := m.wrapForRecipient(s.cfg.MySK, s.cfg.MyPK)
	if !mine {
		// Not for us, so do not advance the watermark, or a real rotation at the same instant
		// would be refused as stale.
		s.membersMu.Unlock()
		s.log.WithField("issuer", m.IssuerPK.String()).WithField("epoch", m.Epoch).
			Debug("group: reconcile: key rotation carries no wrap for us")
		return
	}
	mySK := s.cfg.MySK
	s.membersMu.Unlock()

	key, err := openGroupKey(mySK, wrap.sealerPK(m.IssuerPK), wrap.Sealed)
	if err != nil {
		// Warn, because an unopenable wrap for us means we will stop reading the group.
		s.log.WithError(err).WithField("issuer", m.IssuerPK.String()).
			Warn("group: reconcile: could not unwrap the group key addressed to us")
		return
	}

	now := time.Now().UTC()
	s.membersMu.Lock()
	changed := s.cfg.Record.installKey(m.Epoch, key, m.IssuedAt, now)
	s.mutationSeen = recordMutation(s.mutationSeen, wmKey, m.IssuedAt)
	s.cfg.Record.MutationSeen = copyWatermarks(s.mutationSeen)
	seenSnapshot := copyWatermarks(s.mutationSeen)
	st := keyStateOf(s.cfg.Record)
	epoch := s.cfg.Record.KeyEpoch
	f := s.onKeyChange
	s.membersMu.Unlock()

	s.persistWatermarks(seenSnapshot)
	if !changed {
		return
	}
	// A key we adopted from another admin starts its volume budget here,
	// same as one we minted ourselves — see installKeyLocal.
	s.msgsSealed.Store(0)
	if f != nil {
		f(st)
	}
	// Replay sealed leaves that arrived before this key, or they would be lost for good.
	s.drainDeferredGossip()
	s.log.WithField("issuer", m.IssuerPK.String()).WithField("epoch", epoch).
		Info("group: applied rotated group key")
}
