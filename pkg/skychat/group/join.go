// Package group pkg/skychat/group/join.go c3-app-chat
//
// The join request protocol on the relay listener (Record.Port+relayPortOffset). The
// requester's PK comes from the authenticated transport, never the envelope.
package group

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/routing"
)

// Relay frame kinds. Chat frames (RelayMessage) have no "kind", so empty means a legacy
// chat frame.
const (
	frameKindJoinRequest  = "join_request"
	frameKindJoinResponse = "join_response"
)

// relayFrameProbe reads the kind without committing to an envelope type.
type relayFrameProbe struct {
	Kind string `json:"kind"`
}

// JoinStatus is the outcome the group reports for a join request.
type JoinStatus string

const (
	// JoinStatusAdmitted means the PK holds an allowlist seat and may subscribe. Encrypted
	// groups also send the AES key.
	JoinStatusAdmitted JoinStatus = "admitted"

	// JoinStatusPending — queued for an admin. The requester re-asks
	// on a timer until the answer changes.
	JoinStatusPending JoinStatus = "pending"

	// JoinStatusDenied — an admin refused. Terminal; the requester
	// stops asking.
	JoinStatusDenied JoinStatus = "denied"

	// JoinStatusBanned — the PK is barred. Terminal, and deliberately
	// distinguished from denied so the UI can say which happened.
	JoinStatusBanned JoinStatus = "banned"

	// JoinStatusUnavailable means this visor cannot rule, so ask the next admin. It is not a
	// refusal, and only multi-PK requesters ever get it (handleJoinRequest).
	JoinStatusUnavailable JoinStatus = "unavailable"

	// JoinStatusChallenge asks for a proof of work of the stated bits. Solve it and re-ask the
	// same admin, since every admin asks the same.
	JoinStatusChallenge JoinStatus = "challenge"

	// JoinStatusThrottled means requests arrive too fast. It is retryable, and the request is
	// never stored, so a flood stays cheap for the admin.
	JoinStatusThrottled JoinStatus = "throttled"

	// JoinStatusInfo answers a describe (JoinRequestMsg.Probe). It is not a decision and not
	// terminal, so the join state machine must never act on it (probe.go).
	JoinStatusInfo JoinStatus = "info"
)

// Terminal reports whether the requester should stop re-asking.
func (s JoinStatus) Terminal() bool {
	return s == JoinStatusAdmitted || s == JoinStatusDenied || s == JoinStatusBanned
}

// Decision reports whether the status rules on the requester rather than the responder.
// SendJoinRequestAny keeps asking until one does.
func (s JoinStatus) Decision() bool {
	return s == JoinStatusAdmitted || s == JoinStatusPending ||
		s == JoinStatusDenied || s == JoinStatusBanned
}

// NeedsWork reports whether the group asked for a proof of work (JoinStatusChallenge).
func (s JoinStatus) NeedsWork() bool { return s == JoinStatusChallenge }

// JoinRequestMsg is the frame a prospective member sends. The PK is requester_pk, not
// sender_pk, so an unpatched owner rejects it instead of publishing it as chat.
type JoinRequestMsg struct {
	Kind        string        `json:"kind"`
	GroupID     string        `json:"group_id"`
	RequesterPK cipher.PubKey `json:"requester_pk"`

	// Note is free text shown to the approving admin, bounded by maxJoinNoteLen on receipt.
	Note string `json:"note,omitempty"`

	// PoW is the proof of work, if the group asks for one. A request without it from an older
	// build gets a challenge, not a refusal.
	PoW JoinPoW `json:"pow,omitempty"`

	// AskAgain marks a deliberate retry after a decline, which replaces the denied record
	// after the usual PoW and rate gates. A plain re-ask stays denied.
	AskAgain bool `json:"ask_again,omitempty"`

	// Probe asks for a description only. Older builds treat it as a real join, so send it
	// only to the well-known probe port, which they do not listen on.
	Probe bool `json:"probe,omitempty"`

	// KindsSupported lists the kinds the requester's build knows. Absent means
	// kindsBeforeChannelPrivate, and admins refuse a requester lacking the group's kind.
	KindsSupported []Kind `json:"kinds_supported,omitempty"`

	TS time.Time `json:"ts"`
}

// JoinResponseMsg is the answer on the same stream. On admission it also bootstraps the
// roster and key.
type JoinResponseMsg struct {
	Kind    string     `json:"kind"`
	GroupID string     `json:"group_id"`
	Status  JoinStatus `json:"status"`

	// Name lets the joiner display the real group name rather than
	// whatever the invite link said, which may be stale.
	Name string `json:"name,omitempty"`

	// GroupKind is the group's own kind, which overrides the invite (Kind is the frame
	// discriminator). Empty falls back to the invite and then Mode.
	GroupKind Kind `json:"group_kind,omitempty"`

	// AESKey is the group key, present only when admitted to an encrypted group, so a
	// forwarded invite is inert and the key can be rotated.
	AESKey []byte `json:"aes_key,omitempty"`

	// KeyEpoch numbers the key above. Only the current key is handed over, so a new member
	// cannot read history under retired keys.
	KeyEpoch uint64 `json:"key_epoch,omitempty"`

	// Members and Admins seed the joiner's roster, sent only on admission.
	Members []cipher.PubKey `json:"members,omitempty"`
	Admins  []cipher.PubKey `json:"admins,omitempty"`

	// Muted and ReadOnly seed moderation state so the composer is right at once.
	Muted    []cipher.PubKey `json:"muted,omitempty"`
	ReadOnly bool            `json:"read_only,omitempty"`

	// PeerBackfillDisabled seeds the backfill policy, or a joiner would mirror leaves in a
	// group that turned it off.
	PeerBackfillDisabled bool `json:"peer_backfill_disabled,omitempty"`

	// PoWBits is the required difficulty, sent with a challenge.
	PoWBits uint8 `json:"pow_bits,omitempty"`

	// RetryAfterSec is how long a throttled requester should wait. It is advisory, and the
	// requester's retry timer is the floor.
	RetryAfterSec int `json:"retry_after_sec,omitempty"`

	// Reason is operator-facing text for the non-admitted cases.
	Reason string `json:"reason,omitempty"`

	// Describe-only fields (Status == JoinStatusInfo), zero on a real admission response.

	// Port is Record.Port, the CXO feed port. A short address needs it to join, since the
	// admission listener is at Port+1 and Port is random per group.
	Port uint16 `json:"port,omitempty"`

	// Policy is the admission rule (Record.JoinPolicy), so a UI can offer Join or Send
	// request.
	Policy JoinPolicy `json:"policy,omitempty"`

	// PriceHint is unverified, display-only text about admission cost, reserved for paid
	// channels and empty today. Bounded by maxPriceHintLen.
	PriceHint string `json:"price_hint,omitempty"`

	// Avatar and AvatarMime are describe-only, because members plus a 32 KB image could
	// overrun the 64 KB frame (profile.MaxAvatarBytes).
	Avatar     []byte `json:"avatar,omitempty"`
	AvatarMime string `json:"avatar_mime,omitempty"`
}

// maxJoinNoteLen bounds the note so queued requests stay small in storage.
const maxJoinNoteLen = 280

// joinResponseReadTimeout bounds the wait for the answer. It exceeds relayAckReadTimeout
// since the owner may write the store and publish the roster first.
const joinResponseReadTimeout = 15 * time.Second

// Sentinel errors for the requester side.
var (
	// ErrJoinNoResponse means the relay took our frame but never answered, as an owner
	// without admission control does.
	ErrJoinNoResponse = errors.New("group: join: no response from group (owner may be running an older build)")

	// ErrJoinDenied is returned when an admin refused the request.
	ErrJoinDenied = errors.New("group: join: request denied")

	// ErrJoinBanned is returned when the PK is barred from the group.
	ErrJoinBanned = errors.New("group: join: banned from this group")

	// ErrJoinIdentityMismatch means the envelope's claimed PK did not
	// match the authenticated transport identity.
	ErrJoinIdentityMismatch = errors.New("group: join: requester PK does not match authenticated connection")

	// ErrJoinNoTransportIdentity means the conn had no authenticated peer key, which only a
	// transport other than dmsg or skynet gives.
	ErrJoinNoTransportIdentity = errors.New("group: join: connection has no authenticated peer identity")

	// ErrJoinNoAdmin means no invite-named admin was reachable and able to rule. It is
	// retryable, so the record stays awaiting approval.
	ErrJoinNoAdmin = errors.New("group: join: no admin able to admit is reachable")
)

// maxAdmissionTargets caps the PKs one attempt dials, since invites are attacker-supplied
// text and each PK lengthens the wait. Four keeps it within about 20s.
const maxAdmissionTargets = 4

// admissionOrder lists candidates, founder first (never demoted), then the rest as named,
// without zero keys, duplicates or self.
func admissionOrder(founder, self cipher.PubKey, more ...[]cipher.PubKey) []cipher.PubKey {
	out := make([]cipher.PubKey, 0, maxAdmissionTargets)
	seen := make(map[cipher.PubKey]struct{}, maxAdmissionTargets)
	add := func(pk cipher.PubKey) {
		if pk == (cipher.PubKey{}) || pk == self || len(out) >= maxAdmissionTargets {
			return
		}
		if _, dup := seen[pk]; dup {
			return
		}
		seen[pk] = struct{}{}
		out = append(out, pk)
	}
	add(founder)
	for _, list := range more {
		for _, pk := range list {
			add(pk)
		}
	}
	return out
}

// NewJoinRequest builds a request, solving the proof of work first so the requester pays.
// bits comes from the invite or a challenge, and zero is free.
func NewJoinRequest(groupID string, requester cipher.PubKey, note string, bits uint8) JoinRequestMsg {
	if len(note) > maxJoinNoteLen {
		note = note[:maxJoinNoteLen]
	}
	msg := JoinRequestMsg{
		Kind:        frameKindJoinRequest,
		GroupID:     groupID,
		RequesterPK: requester,
		Note:        note,
		// A copy, so a caller mutating the frame cannot touch the package list.
		KindsSupported: slices.Clone(KindsSupported),
		TS:             time.Now().UTC(),
	}
	if bits = clampJoinPoWBits(bits); bits > 0 {
		now := time.Now().UTC()
		// The solve is bounded. Giving up sends a request that the group answers with a challenge.
		if p, ok := SolveJoinPoW(groupID, requester, bits, now, now.Add(joinPoWSolveBudget)); ok {
			msg.PoW = p
		}
	}
	return msg
}

// joinPoWSolveBudget caps the solve, so a slow machine gets an extra round trip instead
// of hanging.
const joinPoWSolveBudget = 30 * time.Second

// remotePKOf returns the Noise-verified peer key of a relay conn, or false so the caller
// refuses the request.
func remotePKOf(c net.Conn) (cipher.PubKey, bool) {
	if c == nil {
		return cipher.PubKey{}, false
	}
	switch a := c.RemoteAddr().(type) {
	case dmsg.Addr:
		return a.PK, a.PK != cipher.PubKey{}
	case *dmsg.Addr:
		if a == nil {
			return cipher.PubKey{}, false
		}
		return a.PK, a.PK != cipher.PubKey{}
	case appnet.Addr:
		return a.PubKey, a.PubKey != cipher.PubKey{}
	case *appnet.Addr:
		if a == nil {
			return cipher.PubKey{}, false
		}
		return a.PubKey, a.PubKey != cipher.PubKey{}
	case routing.Addr:
		// A conn accepted over a route. Its Noise KK handshake proved this key.
		return a.PubKey, a.PubKey != cipher.PubKey{}
	default:
		return cipher.PubKey{}, false
	}
}

// requesterPK returns the transport's authenticated key, erroring if the envelope claims
// another.
func requesterPK(c net.Conn, msg JoinRequestMsg) (cipher.PubKey, error) {
	pk, ok := remotePKOf(c)
	if !ok {
		return cipher.PubKey{}, ErrJoinNoTransportIdentity
	}
	if msg.RequesterPK != (cipher.PubKey{}) && msg.RequesterPK != pk {
		return cipher.PubKey{}, fmt.Errorf("%w: claimed %s, authenticated %s",
			ErrJoinIdentityMismatch, msg.RequesterPK, pk)
	}
	return pk, nil
}

// JoinRequestHandler decides an identity-verified join request, set by the Manager. It
// must not block long, as the requester waits at most joinResponseReadTimeout.
type JoinRequestHandler func(req JoinRequest) JoinResponseMsg

// JoinRequest is an entry in the approval queue. It is kept after a decision so refusals
// are remembered and can be reversed.
type JoinRequest struct {
	GroupID string        `json:"group_id"`
	PK      cipher.PubKey `json:"pk"`
	Note    string        `json:"note,omitempty"`
	AskedAt time.Time     `json:"asked_at"`

	// PoW is the requester's proof for the policy layer. It is not persisted, so a stored
	// proof is never treated as still valid.
	PoW JoinPoW `json:"-"`

	// AskAgain mirrors JoinRequestMsg.AskAgain and is not persisted, being a property of this
	// arrival only.
	AskAgain bool `json:"-"`

	// KindsSupported mirrors the wire field of this arrival. Not persisted.
	KindsSupported []Kind `json:"-"`

	// Status is pending until an admin rules. An approval also adds the PK to Members, and
	// the entry stays as an audit trail.
	Status JoinStatus `json:"status"`

	DecidedAt time.Time     `json:"decided_at,omitempty"`
	DecidedBy cipher.PubKey `json:"decided_by,omitempty"`
}

// Pending reports whether this request still awaits a decision.
func (r JoinRequest) Pending() bool { return r.Status == JoinStatusPending }

// kindsBeforeChannelPrivate is what a requester that sent no
// KindsSupported understands: every kind that existed before the field.
var kindsBeforeChannelPrivate = []Kind{KindPublic, KindPrivate, KindChannel}

// KindUnderstood reports whether the requester's build knows kind k. A
// build that does not would misread the group, so the admin refuses it.
func (r JoinRequest) KindUnderstood(k Kind) bool {
	if len(r.KindsSupported) == 0 {
		return slices.Contains(kindsBeforeChannelPrivate, k)
	}
	return slices.Contains(r.KindsSupported, k)
}

// sortJoinRequests orders newest first, tie-broken by PK, so both Store backends show the
// same stable order.
func sortJoinRequests(reqs []JoinRequest) {
	slices.SortFunc(reqs, func(a, b JoinRequest) int {
		return cmp.Or(
			b.AskedAt.Compare(a.AskedAt),
			cmp.Compare(a.PK.Hex(), b.PK.Hex()),
		)
	})
}

// The join encode and decode helpers set and check the frame kind in one place.

func encodeJoinRequest(m JoinRequestMsg) ([]byte, error) {
	m.Kind = frameKindJoinRequest
	return json.Marshal(m)
}

func decodeJoinRequest(b []byte) (JoinRequestMsg, error) {
	var m JoinRequestMsg
	if err := json.Unmarshal(b, &m); err != nil {
		return JoinRequestMsg{}, fmt.Errorf("group: decode join request: %w", err)
	}
	if m.Kind != frameKindJoinRequest {
		return JoinRequestMsg{}, fmt.Errorf("group: decode join request: unexpected kind %q", m.Kind)
	}
	if m.GroupID == "" {
		return JoinRequestMsg{}, errors.New("group: decode join request: empty group id")
	}
	if len(m.Note) > maxJoinNoteLen {
		m.Note = m.Note[:maxJoinNoteLen]
	}
	return m, nil
}

func encodeJoinResponse(m JoinResponseMsg) ([]byte, error) {
	m.Kind = frameKindJoinResponse
	return json.Marshal(m)
}

func decodeJoinResponse(b []byte) (JoinResponseMsg, error) {
	var m JoinResponseMsg
	if err := json.Unmarshal(b, &m); err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: decode join response: %w", err)
	}
	if m.Kind != frameKindJoinResponse {
		return JoinResponseMsg{}, fmt.Errorf("group: decode join response: unexpected kind %q", m.Kind)
	}
	switch m.Status {
	case JoinStatusAdmitted, JoinStatusPending, JoinStatusDenied, JoinStatusBanned,
		JoinStatusUnavailable, JoinStatusChallenge, JoinStatusThrottled, JoinStatusInfo:
	default:
		return JoinResponseMsg{}, fmt.Errorf("group: decode join response: unknown status %q", m.Status)
	}
	return m, nil
}

// errForStatus maps a terminal non-admitted status onto its sentinel
// error, so callers can errors.Is rather than string-match.
func errForStatus(s JoinStatus, reason string) error {
	var base error
	switch s {
	case JoinStatusDenied:
		base = ErrJoinDenied
	case JoinStatusBanned:
		base = ErrJoinBanned
	default:
		return nil
	}
	if reason == "" {
		return base
	}
	return fmt.Errorf("%w: %s", base, reason)
}
