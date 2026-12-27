// Package group pkg/skychat/group/gossip_seal.go c3-app-chat
//
// Seals roster/, admin/ and mod/ leaves of encrypted groups under the group key. Unsealed
// legacy leaves still apply, and leaves arriving before their key are parked.
package group

import (
	"bytes"
	"errors"
	"fmt"
)

// gossipSealMagic marks a sealed leaf. The final digit is the format, so a future layout
// takes SKG2 and old binaries reject it without trying to decrypt.
var gossipSealMagic = []byte("SKG1")

// gossipSealNonceLen is the AES-GCM nonce width, fixed by Encrypt in crypto.go.
const gossipSealNonceLen = 12

// deferredGossipCap bounds parked unopenable leaves, since any subscribed feed can publish
// garbage with the magic. Overflow drops the oldest.
const deferredGossipCap = 256

// ErrGossipSealedUnreadable means no held key opens a sealed leaf, so the caller parks it
// for replay rather than dropping it.
var ErrGossipSealedUnreadable = errors.New("group: sealed governance leaf: no key opens it")

// errGossipNoSealKey fails a publish when an encrypted group holds no key, such as a
// joiner awaiting admission, rather than publishing plaintext.
var errGossipNoSealKey = errors.New("group: cannot seal governance leaf: no group key held")

// isSealedGossip reports whether body carries the sealed framing rather
// than a plaintext JSON envelope.
func isSealedGossip(body []byte) bool {
	return len(body) > len(gossipSealMagic) && bytes.HasPrefix(body, gossipSealMagic)
}

// sealGossip wraps a marshaled governance envelope for the feed.
func sealGossip(key, plaintext []byte) ([]byte, error) {
	ciphertext, nonce, err := Encrypt(key, plaintext)
	if err != nil {
		return nil, fmt.Errorf("group: seal governance leaf: %w", err)
	}
	if len(nonce) != gossipSealNonceLen {
		return nil, fmt.Errorf("group: seal governance leaf: nonce is %d bytes, want %d", len(nonce), gossipSealNonceLen)
	}
	out := make([]byte, 0, len(gossipSealMagic)+len(nonce)+len(ciphertext))
	out = append(out, gossipSealMagic...)
	out = append(out, nonce...)
	out = append(out, ciphertext...)
	return out, nil
}

// openGossip returns the plaintext envelope in body, trying each key. An unsealed body is
// legacy and returned unchanged.
func openGossip(keys [][]byte, body []byte) ([]byte, error) {
	if !isSealedGossip(body) {
		return body, nil
	}
	framed := body[len(gossipSealMagic):]
	if len(framed) <= gossipSealNonceLen {
		return nil, fmt.Errorf("group: sealed governance leaf: %d bytes after the magic, want more than %d",
			len(framed), gossipSealNonceLen)
	}
	nonce := framed[:gossipSealNonceLen]
	ciphertext := framed[gossipSealNonceLen:]
	pt, err := decryptWithRing(keys, ciphertext, nonce)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGossipSealedUnreadable, err)
	}
	return pt, nil
}

// sealGossipBody seals an envelope for an encrypted group and leaves a plaintext group's
// alone. It errors with no key, since a plaintext leaf would stay readable forever.
func (s *Session) sealGossipBody(body []byte) ([]byte, error) {
	s.membersMu.RLock()
	encrypted := s.cfg.Record.Encrypted()
	key := append([]byte(nil), s.cfg.Record.AESKey...)
	s.membersMu.RUnlock()
	if !encrypted {
		return body, nil
	}
	if len(key) != 32 {
		return nil, errGossipNoSealKey
	}
	return sealGossip(key, body)
}

// deferredGossipLeaf is one parked leaf plus the family it belongs to, so
// the drain can route it back to the right reconciler.
type deferredGossipLeaf struct {
	family string
	body   []byte
}

// openOrPark returns a leaf's plaintext, or false. A leaf under a key not yet held is
// parked for the next key install, and anything else unreadable is dropped.
func (s *Session) openOrPark(family string, body []byte) ([]byte, bool) {
	if !isSealedGossip(body) {
		return body, true
	}
	pt, err := openGossip(s.decryptionKeys(), body)
	if err == nil {
		return pt, true
	}
	if errors.Is(err, ErrGossipSealedUnreadable) {
		s.parkGossipLeaf(family, body)
		s.log.WithField("family", family).
			Debug("group: reconcile: parking a sealed governance leaf until a key arrives that opens it")
		return nil, false
	}
	s.log.WithError(err).WithField("family", family).
		Debug("group: reconcile: dropping a malformed sealed governance leaf")
	return nil, false
}

// parkGossipLeaf files a leaf for replay after the next key install.
func (s *Session) parkGossipLeaf(family string, body []byte) {
	s.deferredGossipMu.Lock()
	defer s.deferredGossipMu.Unlock()
	// Copy: the body belongs to the subscriber's event batch, which the
	// caller is free to reuse once the callback returns.
	s.deferredGossip = append(s.deferredGossip, deferredGossipLeaf{
		family: family,
		body:   append([]byte(nil), body...),
	})
	if len(s.deferredGossip) > deferredGossipCap {
		s.deferredGossip = s.deferredGossip[len(s.deferredGossip)-deferredGossipCap:]
	}
}

// drainDeferredGossip replays parked leaves after a key install. Do not call it with
// membersMu held, because every reconciler takes it.
func (s *Session) drainDeferredGossip() {
	s.deferredGossipMu.Lock()
	parked := s.deferredGossip
	s.deferredGossip = nil
	s.deferredGossipMu.Unlock()
	defer s.unreadLeavesReplay()
	if len(parked) == 0 {
		return
	}
	s.log.WithField("count", len(parked)).
		Debug("group: reconcile: replaying governance leaves parked before the key arrived")
	for _, d := range parked {
		switch d.family {
		case familyRoster:
			s.applyRosterLeaf(d.body)
		case familyAdmin:
			s.applyAdminLeaf(d.body)
		case familyMod:
			s.applyModLeaf(d.body)
		}
	}
}
