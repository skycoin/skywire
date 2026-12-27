// Package group pkg/skychat/group/gossip.go c3-app-chat
//
// Signed admin and roster gossip envelopes (docs/skychat_group_gossip_rfc.md, #2636),
// secp256k1 over a canonical byte layout that is independent of the JSON wire form.

package group

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// RosterOp is the kind of roster mutation, a small integer rather than a string so a future
// op never overlaps an old binary's parse.
type RosterOp uint8

const (
	// RosterOpAdd records a peer being added to the member set.
	// Idempotent: applying twice is a no-op.
	RosterOpAdd RosterOp = 1
	// RosterOpRemove records a peer being removed from the member
	// set. Idempotent: applying to a peer already absent is a no-op.
	RosterOpRemove RosterOp = 2
)

// AdminOp is the kind of admin-set mutation. Parallel to RosterOp.
type AdminOp uint8

const (
	// AdminOpPromote grants admin authority to PeerPK.
	// Idempotent: applying twice is a no-op.
	AdminOpPromote AdminOp = 1
	// AdminOpDemote revokes admin from PeerPK, a no-op for a non-admin. Apply rejects
	// demoting the founder (Record.OwnerPK).
	AdminOpDemote AdminOp = 2
)

// RosterMutation is one signed add or remove of a member, issued by an admin and applied
// by each subscriber. The signature covers the canonical bytes, not the JSON.
type RosterMutation struct {
	GroupID   uuid.UUID     `json:"group_id"`
	Op        RosterOp      `json:"op"`
	PeerPK    cipher.PubKey `json:"peer_pk"`
	ParentSeq uint64        `json:"parent_seq"`
	IssuedAt  time.Time     `json:"issued_at"`
	IssuerPK  cipher.PubKey `json:"issuer_pk"`
	Signature cipher.Sig    `json:"signature"`
}

// AdminMutation is one signed promote or demote in the admin set, a separate struct so
// each mutation's feed path scope is obvious to the subscriber.
type AdminMutation struct {
	GroupID   uuid.UUID     `json:"group_id"`
	Op        AdminOp       `json:"op"`
	PeerPK    cipher.PubKey `json:"peer_pk"`
	ParentSeq uint64        `json:"parent_seq"`
	IssuedAt  time.Time     `json:"issued_at"`
	IssuerPK  cipher.PubKey `json:"issuer_pk"`
	Signature cipher.Sig    `json:"signature"`
}

// canonicalBytesRoster returns the bytes signed for a roster mutation, in fixed order.
// Adding a field requires bumping the leading version byte.
func canonicalBytesRoster(m RosterMutation) []byte {
	// Pre-size: 1 (version) + 1 (domain) + 16 (uuid) + 1 (op) + 33 (pk) + 8 (seq) + 8 (ts) + 33 (issuer)
	buf := make([]byte, 0, 1+1+16+1+33+8+8+33)
	buf = append(buf, gossipCanonicalVersion, domainRoster)
	buf = append(buf, m.GroupID[:]...)
	buf = append(buf, byte(m.Op))
	buf = append(buf, m.PeerPK[:]...)
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], m.ParentSeq)
	buf = append(buf, seq[:]...)
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(m.IssuedAt.UTC().UnixNano())) //nolint:gosec
	buf = append(buf, ts[:]...)
	buf = append(buf, m.IssuerPK[:]...)

	sum := sha256.Sum256(buf)
	return sum[:]
}

// canonicalBytesAdmin is the parallel canonicalizer for
// AdminMutation. Identical layout aside from the Op type tag.
func canonicalBytesAdmin(m AdminMutation) []byte {
	buf := make([]byte, 0, 1+1+16+1+33+8+8+33)
	buf = append(buf, gossipCanonicalVersion, domainAdmin)
	buf = append(buf, m.GroupID[:]...)
	buf = append(buf, byte(m.Op))
	buf = append(buf, m.PeerPK[:]...)
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], m.ParentSeq)
	buf = append(buf, seq[:]...)
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(m.IssuedAt.UTC().UnixNano())) //nolint:gosec
	buf = append(buf, ts[:]...)
	buf = append(buf, m.IssuerPK[:]...)
	sum := sha256.Sum256(buf)
	return sum[:]
}

// gossipCanonicalVersion is the leading version byte of every canonical layout. Bump it
// only on incompatible changes, so old verifiers reject with ErrUnknownCanonicalVersion.
const gossipCanonicalVersion byte = 1

// Domain tags keep a signature on one envelope type from verifying as another. Without
// them any member could replay a roster leaf as an admin promotion of themselves.
const (
	domainRoster byte = 1
	domainAdmin  byte = 2
	domainMod    byte = 3
	domainKey    byte = 4
)

// Sentinel errors. Tests assert these directly; callers can
// errors.Is them off the returned err.
var (
	// ErrGossipBadSignature is returned by Verify when the signature does not bind to
	// (IssuerPK, canonicalBytes), including a zero IssuerPK.
	ErrGossipBadSignature = errors.New("gossip: bad signature")

	// ErrGossipMissingFields is returned when a required field is zero at sign or verify.
	ErrGossipMissingFields = errors.New("gossip: missing required field")

	// ErrGossipUnknownOp is returned for an Op outside the defined range, so a future op is
	// dropped rather than applied with unknown meaning.
	ErrGossipUnknownOp = errors.New("gossip: unknown op")

	// ErrGossipDemoteFounder is returned when an AdminMutation would demote the founder.
	// The reconciler rejects it before changing the admin set.
	ErrGossipDemoteFounder = errors.New("gossip: cannot demote founder")
)

// SignRoster sets IssuerPK and Signature on m using sec. The caller must already have set
// GroupID, Op, PeerPK, IssuedAt and any ParentSeq.
func SignRoster(m *RosterMutation, sec cipher.SecKey) error {
	if m == nil {
		return ErrGossipMissingFields
	}
	if m.GroupID == (uuid.UUID{}) || m.PeerPK == (cipher.PubKey{}) || m.IssuedAt.IsZero() {
		return ErrGossipMissingFields
	}
	if m.Op != RosterOpAdd && m.Op != RosterOpRemove {
		return ErrGossipUnknownOp
	}
	pk, err := sec.PubKey()
	if err != nil {
		return fmt.Errorf("derive issuer pubkey: %w", err)
	}
	m.IssuerPK = pk
	sig, err := cipher.SignPayload(canonicalBytesRoster(*m), sec)
	if err != nil {
		return fmt.Errorf("sign roster mutation: %w", err)
	}
	m.Signature = sig
	return nil
}

// SignAdmin is the parallel signer for AdminMutation.
func SignAdmin(m *AdminMutation, sec cipher.SecKey) error {
	if m == nil {
		return ErrGossipMissingFields
	}
	if m.GroupID == (uuid.UUID{}) || m.PeerPK == (cipher.PubKey{}) || m.IssuedAt.IsZero() {
		return ErrGossipMissingFields
	}
	if m.Op != AdminOpPromote && m.Op != AdminOpDemote {
		return ErrGossipUnknownOp
	}
	pk, err := sec.PubKey()
	if err != nil {
		return fmt.Errorf("derive issuer pubkey: %w", err)
	}
	m.IssuerPK = pk
	sig, err := cipher.SignPayload(canonicalBytesAdmin(*m), sec)
	if err != nil {
		return fmt.Errorf("sign admin mutation: %w", err)
	}
	m.Signature = sig
	return nil
}

// VerifyRoster checks only the signature and fields. The reconciler must check that the
// issuer is an admin and that ParentSeq is sensible.
func VerifyRoster(m RosterMutation) error {
	if m.GroupID == (uuid.UUID{}) || m.PeerPK == (cipher.PubKey{}) ||
		m.IssuerPK == (cipher.PubKey{}) || m.IssuedAt.IsZero() ||
		m.Signature == (cipher.Sig{}) {
		return ErrGossipMissingFields
	}
	if m.Op != RosterOpAdd && m.Op != RosterOpRemove {
		return ErrGossipUnknownOp
	}
	if err := cipher.VerifyPubKeySignedPayload(m.IssuerPK, m.Signature, canonicalBytesRoster(m)); err != nil {
		return fmt.Errorf("%w: %v", ErrGossipBadSignature, err)
	}
	return nil
}

// VerifyAdmin is the parallel verifier for AdminMutation.
func VerifyAdmin(m AdminMutation) error {
	if m.GroupID == (uuid.UUID{}) || m.PeerPK == (cipher.PubKey{}) ||
		m.IssuerPK == (cipher.PubKey{}) || m.IssuedAt.IsZero() ||
		m.Signature == (cipher.Sig{}) {
		return ErrGossipMissingFields
	}
	if m.Op != AdminOpPromote && m.Op != AdminOpDemote {
		return ErrGossipUnknownOp
	}
	if err := cipher.VerifyPubKeySignedPayload(m.IssuerPK, m.Signature, canonicalBytesAdmin(m)); err != nil {
		return fmt.Errorf("%w: %v", ErrGossipBadSignature, err)
	}
	return nil
}

// MarshalRoster returns the JSON wire encoding of m.
func MarshalRoster(m RosterMutation) ([]byte, error) { return json.Marshal(m) }

// MarshalAdmin returns the JSON wire encoding of m.
func MarshalAdmin(m AdminMutation) ([]byte, error) { return json.Marshal(m) }

// UnmarshalRoster decodes a JSON envelope into a RosterMutation and verifies its
// signature.
func UnmarshalRoster(data []byte) (RosterMutation, error) {
	var m RosterMutation
	if err := json.Unmarshal(data, &m); err != nil {
		return RosterMutation{}, fmt.Errorf("decode roster mutation: %w", err)
	}
	if err := VerifyRoster(m); err != nil {
		return RosterMutation{}, err
	}
	return m, nil
}

// UnmarshalAdmin is the parallel decoder for AdminMutation.
func UnmarshalAdmin(data []byte) (AdminMutation, error) {
	var m AdminMutation
	if err := json.Unmarshal(data, &m); err != nil {
		return AdminMutation{}, fmt.Errorf("decode admin mutation: %w", err)
	}
	if err := VerifyAdmin(m); err != nil {
		return AdminMutation{}, err
	}
	return m, nil
}
