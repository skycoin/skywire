// Package group pkg/skychat/group/moderation.go c3-app-chat
//
// Signed ban, mute and read-only envelopes. Ban is structural through the allowlist. Mute
// and the rest are only reader-side drops, so a patched client can still emit them.
package group

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// ModerationPathPrefix is the CXO path prefix of signed moderation envelopes on an admin's
// feed, as "<ModerationPathPrefix>/<seq>".
const ModerationPathPrefix = "mod"

// ModOp is the kind of moderation mutation. The domain tag, not the op value, keeps these
// apart from the other envelope families.
type ModOp uint8

const (
	// ModOpBan bars PeerPK, removing its seat and membership, refusing joins and dropping its
	// leaves. Idempotent.
	ModOpBan ModOp = 1

	// ModOpUnban lifts a ban. It does not re-admit, so the PK must ask to join again.
	ModOpUnban ModOp = 2

	// ModOpMute restricts PeerPK from posting while leaving read
	// access intact. Idempotent.
	ModOpMute ModOp = 3

	// ModOpUnmute lifts a mute. Idempotent.
	ModOpUnmute ModOp = 4

	// ModOpReadOnly suspends posting for every non-admin. It is group-scoped, so PeerPK is zero.
	ModOpReadOnly ModOp = 5

	// ModOpReadWrite lifts read-only. Group-scope, PeerPK zero.
	ModOpReadWrite ModOp = 6

	// ModOpPeerBackfillOn lets any member serve history, not only admins. PeerPK is zero.
	// See Record.PeerBackfillDisabled.
	ModOpPeerBackfillOn ModOp = 7

	// ModOpPeerBackfillOff restricts serving to admins only — the
	// original topology. Group-scope, PeerPK zero.
	ModOpPeerBackfillOff ModOp = 8

	// ModOpMessageRemove deletes one message for everyone. PeerPK is its sender, and
	// MessageTSNano and MessageSHA256 pin the message. See message_remove.go.
	ModOpMessageRemove ModOp = 9

	// ModOpMessagePin and ModOpMessageUnpin pin or unpin one message for the
	// group. They name the message like ModOpMessageRemove. See message_pin.go.
	ModOpMessagePin   ModOp = 10
	ModOpMessageUnpin ModOp = 11

	// ModOpPermissions sets what members may post and the slow mode
	// interval. Group-scope, PeerPK zero. See permissions.go.
	ModOpPermissions ModOp = 12

	// ModOpGroupInfo renames the group. Group-scope, PeerPK zero.
	ModOpGroupInfo ModOp = 13
)

// isGroupScoped reports whether op targets the group as a whole rather
// than a specific peer — the ops for which a zero PeerPK is legal.
func (o ModOp) isGroupScoped() bool {
	return o == ModOpReadOnly || o == ModOpReadWrite ||
		o == ModOpPeerBackfillOn || o == ModOpPeerBackfillOff ||
		o == ModOpPermissions || o == ModOpGroupInfo
}

// isValid reports whether op is a defined moderation op.
func (o ModOp) isValid() bool {
	return o >= ModOpBan && o <= ModOpGroupInfo
}

// targetsMessage reports whether op names one message by MessageTSNano and
// MessageSHA256.
func (o ModOp) targetsMessage() bool {
	return o == ModOpMessageRemove || o == ModOpMessagePin || o == ModOpMessageUnpin
}

// ModerationMutation is one admin-signed moderation instruction. PeerPK is zero for
// group-scoped ops, and the signature covers the moderation domain tag.
type ModerationMutation struct {
	GroupID   uuid.UUID     `json:"group_id"`
	Op        ModOp         `json:"op"`
	PeerPK    cipher.PubKey `json:"peer_pk"`
	ParentSeq uint64        `json:"parent_seq"`
	IssuedAt  time.Time     `json:"issued_at"`
	IssuerPK  cipher.PubKey `json:"issuer_pk"`
	Signature cipher.Sig    `json:"signature"`

	// MessageTSNano and MessageSHA256 name the target of ModOpMessageRemove
	// and must be zero for every other op.
	MessageTSNano int64  `json:"message_ts_nano,omitempty"`
	MessageSHA256 string `json:"message_sha256,omitempty"`

	// Permissions and SlowModeSec carry the state ModOpPermissions sets, and
	// must be zero for every other op.
	Permissions MemberPermissions `json:"permissions,omitempty"`
	SlowModeSec uint32            `json:"slow_mode_sec,omitempty"`

	// GroupName is the new name ModOpGroupInfo sets, and must be empty for
	// every other op.
	GroupName string `json:"group_name,omitempty"`
}

// ErrGossipBanFounder is returned for a ban or mute of the founder, which would let a
// promoted admin take over the group.
var ErrGossipBanFounder = errors.New("gossip: cannot ban or mute founder")

// canonicalBytesMod returns the signed bytes of a moderation mutation, laid out as
// canonicalBytesRoster with the moderation domain tag.
func canonicalBytesMod(m ModerationMutation) []byte {
	buf := make([]byte, 0, 1+1+16+1+33+8+8+33)
	buf = append(buf, gossipCanonicalVersion, domainMod)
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
	// Appended only for the ops that carry them, so the signed bytes of
	// every older op stay what they were.
	switch {
	case m.Op.targetsMessage():
		var msgTS [8]byte
		binary.BigEndian.PutUint64(msgTS[:], uint64(m.MessageTSNano)) //nolint:gosec
		buf = append(buf, msgTS[:]...)
		sha, _ := hex.DecodeString(m.MessageSHA256) //nolint:errcheck // checked by modRequiredFieldsOK
		buf = append(buf, sha...)
	case m.Op == ModOpPermissions:
		buf = binary.BigEndian.AppendUint32(buf, uint32(m.Permissions))
		buf = binary.BigEndian.AppendUint32(buf, m.SlowModeSec)
	case m.Op == ModOpGroupInfo:
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(m.GroupName))) //nolint:gosec // bounded by modRequiredFieldsOK
		buf = append(buf, m.GroupName...)
	}
	sum := sha256.Sum256(buf)
	return sum[:]
}

// modRequiredFieldsOK checks zero-value rules for sign and verify. Group-scoped ops forbid
// PeerPK, since it is signed and would allow two forms of one toggle.
func modRequiredFieldsOK(m ModerationMutation) bool {
	if m.GroupID == (uuid.UUID{}) || m.IssuedAt.IsZero() {
		return false
	}
	if m.Op.targetsMessage() {
		sha, err := hex.DecodeString(m.MessageSHA256)
		if err != nil || len(sha) != sha256.Size || hex.EncodeToString(sha) != m.MessageSHA256 || m.MessageTSNano == 0 {
			return false
		}
	} else if m.MessageTSNano != 0 || m.MessageSHA256 != "" {
		return false
	}
	if m.Op == ModOpPermissions {
		if m.Permissions&^PermissionsAll != 0 || !SlowModeValid(m.SlowModeSec) {
			return false
		}
	} else if m.Permissions != 0 || m.SlowModeSec != 0 {
		return false
	}
	if m.Op == ModOpGroupInfo {
		if strings.TrimSpace(m.GroupName) == "" || len(m.GroupName) > metaMaxNameLen {
			return false
		}
	} else if m.GroupName != "" {
		return false
	}
	if m.Op.isGroupScoped() {
		return m.PeerPK == (cipher.PubKey{})
	}
	return m.PeerPK != (cipher.PubKey{})
}

// SignMod fills in IssuerPK and Signature using sec. It returns ErrGossipMissingFields,
// ErrGossipUnknownOp or the cipher.SignPayload error.
func SignMod(m *ModerationMutation, sec cipher.SecKey) error {
	if m == nil {
		return ErrGossipMissingFields
	}
	if !m.Op.isValid() {
		return ErrGossipUnknownOp
	}
	if !modRequiredFieldsOK(*m) {
		return ErrGossipMissingFields
	}
	pk, err := sec.PubKey()
	if err != nil {
		return fmt.Errorf("derive issuer pubkey: %w", err)
	}
	m.IssuerPK = pk
	sig, err := cipher.SignPayload(canonicalBytesMod(*m), sec)
	if err != nil {
		return fmt.Errorf("sign moderation mutation: %w", err)
	}
	m.Signature = sig
	return nil
}

// VerifyMod checks that the signature binds IssuerPK to the canonical bytes. It does NOT
// check that the issuer is an admin, or ParentSeq.
func VerifyMod(m ModerationMutation) error {
	if !m.Op.isValid() {
		return ErrGossipUnknownOp
	}
	if !modRequiredFieldsOK(m) || m.IssuerPK == (cipher.PubKey{}) || m.Signature == (cipher.Sig{}) {
		return ErrGossipMissingFields
	}
	if err := cipher.VerifyPubKeySignedPayload(m.IssuerPK, m.Signature, canonicalBytesMod(m)); err != nil {
		return fmt.Errorf("%w: %v", ErrGossipBadSignature, err)
	}
	return nil
}

// MarshalMod returns the JSON wire encoding of m.
func MarshalMod(m ModerationMutation) ([]byte, error) { return json.Marshal(m) }

// UnmarshalMod decodes a JSON wire envelope into a ModerationMutation
// and verifies the signature.
func UnmarshalMod(data []byte) (ModerationMutation, error) {
	var m ModerationMutation
	if err := json.Unmarshal(data, &m); err != nil {
		return ModerationMutation{}, fmt.Errorf("decode moderation mutation: %w", err)
	}
	if err := VerifyMod(m); err != nil {
		return ModerationMutation{}, err
	}
	return m, nil
}
