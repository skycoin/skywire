// Package pairing pkg/skychat/pairing/ratchet.go c3-app-chat
//
// The per-pair ratchet. Each side publishes signed ratchet public keys at
// ratchet/<generation>, keeps old ones for resyncs, and drops old secrets.
package pairing

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// RatchetPathPrefix prefixes announcements as "<RatchetPathPrefix>/<generation>", separate
// from MessagePathPrefix so they route without parsing.
const RatchetPathPrefix = "ratchet"

const (
	// ratchetMaxAge is how long a ratchet key stays current, so an identity leak exposes at
	// most a day of messages.
	ratchetMaxAge = 24 * time.Hour

	// ratchetMaxMessages is how many messages one ratchet key may cover.
	ratchetMaxMessages = 512

	// ratchetRingCap is how many past epoch keys are kept. Older history stops opening by
	// design, since any kept key is exposed by a disk compromise.
	ratchetRingCap = 256
)

// errNoPeerRatchet means the peer has not announced a ratchet key, so the caller must use
// the legacy static pair key.
var errNoPeerRatchet = errors.New("pairing: peer has not announced a ratchet key")

// RatchetAnnounce is one side's published ratchet public key.
type RatchetAnnounce struct {
	// Generation counts this side's ratchet keys from 1, for the leaf path and picking the
	// newest. It is not the epoch.
	Generation uint64 `json:"generation"`

	// RatchetPK is the announcer's ratchet public key. The secret never leaves that visor and
	// is destroyed on retirement.
	RatchetPK cipher.PubKey `json:"ratchet_pk"`

	IssuedAt  time.Time     `json:"issued_at"`
	IssuerPK  cipher.PubKey `json:"issuer_pk"`
	Signature cipher.Sig    `json:"signature"`
}

// ratchetCanonicalVersion prefixes the signed bytes so a future layout
// change cannot be confused with this one.
const ratchetCanonicalVersion byte = 1

// canonicalBytesRatchet returns the signed bytes of an announcement. All fields are fixed
// width, so concatenation is unambiguous.
func canonicalBytesRatchet(a RatchetAnnounce) []byte {
	buf := make([]byte, 0, 1+8+33+8+33)
	buf = append(buf, ratchetCanonicalVersion)
	var gen [8]byte
	binary.BigEndian.PutUint64(gen[:], a.Generation)
	buf = append(buf, gen[:]...)
	buf = append(buf, a.RatchetPK[:]...)
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(a.IssuedAt.UTC().UnixNano())) //nolint:gosec
	buf = append(buf, ts[:]...)
	buf = append(buf, a.IssuerPK[:]...)
	return buf
}

// signRatchet fills in IssuerPK + Signature using sec.
func signRatchet(a *RatchetAnnounce, sec cipher.SecKey) error {
	if a == nil || a.Generation == 0 || a.RatchetPK == (cipher.PubKey{}) || a.IssuedAt.IsZero() {
		return errors.New("pairing: ratchet: announcement is missing required fields")
	}
	pk, err := sec.PubKey()
	if err != nil {
		return fmt.Errorf("pairing: ratchet: derive issuer pubkey: %w", err)
	}
	a.IssuerPK = pk
	sig, err := cipher.SignPayload(canonicalBytesRatchet(*a), sec)
	if err != nil {
		return fmt.Errorf("pairing: ratchet: sign: %w", err)
	}
	a.Signature = sig
	return nil
}

// verifyRatchet checks the signature and that expectPK, the peer whose feed we read, issued
// it. Otherwise anyone's signature would pass.
func verifyRatchet(a RatchetAnnounce, expectPK cipher.PubKey) error {
	if a.Generation == 0 || a.RatchetPK == (cipher.PubKey{}) || a.IssuedAt.IsZero() ||
		a.IssuerPK == (cipher.PubKey{}) || a.Signature == (cipher.Sig{}) {
		return errors.New("pairing: ratchet: announcement is missing required fields")
	}
	if a.IssuerPK != expectPK {
		return fmt.Errorf("pairing: ratchet: announcement issued by %s, want %s", a.IssuerPK, expectPK)
	}
	if err := cipher.VerifyPubKeySignedPayload(a.IssuerPK, a.Signature, canonicalBytesRatchet(a)); err != nil {
		return fmt.Errorf("pairing: ratchet: bad signature: %w", err)
	}
	return nil
}

// marshalRatchet / unmarshalRatchet are the wire codec for the leaf value.
func marshalRatchet(a RatchetAnnounce) ([]byte, error) { return json.Marshal(a) }

func unmarshalRatchet(body []byte, expectPK cipher.PubKey) (RatchetAnnounce, error) {
	var a RatchetAnnounce
	if err := json.Unmarshal(body, &a); err != nil {
		return RatchetAnnounce{}, fmt.Errorf("pairing: ratchet: decode: %w", err)
	}
	if err := verifyRatchet(a, expectPK); err != nil {
		return RatchetAnnounce{}, err
	}
	return a, nil
}

// epochEntry is one derived epoch key plus the bookkeeping that decides
// when it may be dropped.
type epochEntry struct {
	ID      EpochID
	Key     pairKey
	AddedAt time.Time
}

// ratchetState is a pair's live ratchet and ring of epoch keys. It has its own mutex
// because Send and onUpdate use it concurrently.
type ratchetState struct {
	mu sync.Mutex

	// myGen, myPK and mySK are our ratchet keypair. rotate overwrites mySK, which is what gives
	// forward secrecy.
	myGen uint64
	myPK  cipher.PubKey
	mySK  cipher.SecKey

	// peerGen / peerPK track the newest announcement we have accepted
	// from the peer. Zero until the first one arrives.
	peerGen uint64
	peerPK  cipher.PubKey

	// current names the epoch Send seals under, derived from (mySK,
	// peerPK). Zero when we have no peer announcement yet.
	current EpochID

	// ring holds every epoch key we can still open with, newest first,
	// capped at ratchetRingCap. Includes the current epoch.
	ring []epochEntry

	// sealed counts messages sent under the current epoch, for the
	// volume half of the rotation policy.
	sealed uint64

	// rotatedAt is when the current ratchet secret was minted.
	rotatedAt time.Time
}

// newRatchetState mints a first keypair, so our announcement can go out before the peer
// announces.
func newRatchetState(now time.Time) *ratchetState {
	pk, sk := cipher.GenerateKeyPair()
	return &ratchetState{myGen: 1, myPK: pk, mySK: sk, rotatedAt: now.UTC()}
}

// announce returns the announcement for our current generation.
func (r *ratchetState) announce(sec cipher.SecKey, now time.Time) (RatchetAnnounce, error) {
	r.mu.Lock()
	a := RatchetAnnounce{Generation: r.myGen, RatchetPK: r.myPK, IssuedAt: now.UTC()}
	r.mu.Unlock()
	if err := signRatchet(&a, sec); err != nil {
		return RatchetAnnounce{}, err
	}
	return a, nil
}

// observePeer records a peer announcement and reports whether we moved to a new epoch.
// Older generations still yield keys but never become current, as resyncs replay them.
func (r *ratchetState) observePeer(a RatchetAnnounce, now time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Derive even for an older generation, since messages may already sit in the feed under it.
	id, key, err := deriveEpochKey(r.mySK, r.myPK, a.RatchetPK)
	if err != nil {
		return false, err
	}
	r.installLocked(id, key, now)

	if a.Generation <= r.peerGen {
		return false, nil
	}
	r.peerGen = a.Generation
	r.peerPK = a.RatchetPK
	r.current = id
	r.sealed = 0
	return true, nil
}

// installLocked adds an epoch key to the ring, newest first, dropping
// the oldest past the cap. Idempotent on ID.
func (r *ratchetState) installLocked(id EpochID, key pairKey, now time.Time) {
	for _, e := range r.ring {
		if e.ID == id {
			return
		}
	}
	r.ring = append([]epochEntry{{ID: id, Key: key, AddedAt: now.UTC()}}, r.ring...)
	if len(r.ring) > ratchetRingCap {
		// Dropping old keys is intended. Past this point the old ciphertext cannot be opened, even
		// by someone who steals the disk.
		r.ring = r.ring[:ratchetRingCap]
	}
}

// currentEpoch returns the epoch to seal with, or false when the peer
// has not announced yet and the caller must use the legacy pair key.
func (r *ratchetState) currentEpoch() (EpochID, pairKey, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current.IsZero() {
		return EpochID{}, nil, false
	}
	for _, e := range r.ring {
		if e.ID == r.current {
			return e.ID, e.Key, true
		}
	}
	return EpochID{}, nil, false
}

// keyFor returns the epoch key for id.
func (r *ratchetState) keyFor(id EpochID) (pairKey, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.ring {
		if e.ID == id {
			return e.Key, true
		}
	}
	return nil, false
}

// generation returns our current ratchet generation.
func (r *ratchetState) generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.myGen
}

// noteSent bumps the volume counter for the current epoch.
func (r *ratchetState) noteSent() {
	r.mu.Lock()
	r.sealed++
	r.mu.Unlock()
}

// rotationDue reports whether to replace our ratchet secret. It is never true before the
// peer announces, as generations would be wasted.
func (r *ratchetState) rotationDue(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current.IsZero() {
		return false
	}
	if r.sealed >= ratchetMaxMessages {
		return true
	}
	return now.UTC().Sub(r.rotatedAt) >= ratchetMaxAge
}

// rotate destroys the old secret, mints a new keypair, re-derives the current epoch and
// returns the new generation. Identity keys cannot reopen old epochs.
func (r *ratchetState) rotate(now time.Time) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()

	pk, sk := cipher.GenerateKeyPair()
	r.myGen++
	r.myPK, r.mySK = pk, sk
	r.rotatedAt = now.UTC()
	r.sealed = 0

	if r.peerPK != (cipher.PubKey{}) {
		if id, key, err := deriveEpochKey(r.mySK, r.myPK, r.peerPK); err == nil {
			r.installLocked(id, key, now)
			r.current = id
		}
	}
	return r.myGen
}

// snapshot returns the persistable form. Save it on every change, or a restart strands the
// peer on a key we no longer hold.
func (r *ratchetState) snapshot() RatchetState {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := RatchetState{
		Generation:     r.myGen,
		RatchetPK:      r.myPK,
		RatchetSK:      r.mySK,
		PeerGeneration: r.peerGen,
		PeerRatchetPK:  r.peerPK,
		Current:        r.current,
		RotatedAt:      r.rotatedAt,
		Sealed:         r.sealed,
		Ring:           make([]PersistedEpoch, 0, len(r.ring)),
	}
	for _, e := range r.ring {
		out.Ring = append(out.Ring, PersistedEpoch{ID: e.ID, Key: append(pairKey(nil), e.Key...), AddedAt: e.AddedAt})
	}
	return out
}

// restoreRatchetState rebuilds the state from a snapshot. One without a usable secret is
// replaced by a fresh ratchet so the pair can still seal.
func restoreRatchetState(st RatchetState, now time.Time) *ratchetState {
	if st.Generation == 0 || st.RatchetPK == (cipher.PubKey{}) || st.RatchetSK == (cipher.SecKey{}) {
		return newRatchetState(now)
	}
	r := &ratchetState{
		myGen:     st.Generation,
		myPK:      st.RatchetPK,
		mySK:      st.RatchetSK,
		peerGen:   st.PeerGeneration,
		peerPK:    st.PeerRatchetPK,
		current:   st.Current,
		rotatedAt: st.RotatedAt,
		sealed:    st.Sealed,
		ring:      make([]epochEntry, 0, len(st.Ring)),
	}
	for _, e := range st.Ring {
		if len(e.Key) != 32 {
			continue
		}
		r.ring = append(r.ring, epochEntry{ID: e.ID, Key: append(pairKey(nil), e.Key...), AddedAt: e.AddedAt})
	}
	if r.rotatedAt.IsZero() {
		r.rotatedAt = now.UTC()
	}
	return r
}
