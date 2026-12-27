// Package group pkg/skychat/group/group.go c3-app-chat
//
// Package group implements federated group chat on CXO feeds. Every member publishes to
// their own feed, admins aggregate, and only admin-signed governance counts.
package group

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Mode is the persisted encryption switch and invite wire field, derived from Kind.
// Prefer Record.Encrypted() over comparing it.
type Mode string

const (
	// ModePublic is plaintext JSON bodies on the feed, readable by anyone the owner allowlists.
	ModePublic Mode = "public"

	// ModePrivate is AES-256-GCM bodies. The key reaches a joiner in JoinResponseMsg, and
	// legacy invite links that carry it still work.
	ModePrivate Mode = "private"
)

// IsValid returns true for the two recognized modes.
func (m Mode) IsValid() bool {
	return m == ModePublic || m == ModePrivate
}

// Kind is the user-facing group type, which decides admission, who may publish and (via
// modeForKind) encryption.
type Kind string

const (
	// KindPublic — open admission, plaintext bodies, everyone posts.
	KindPublic Kind = "public"

	// KindPrivate — admin-approved admission, encrypted bodies.
	KindPrivate Kind = "private"

	// KindChannel is open admission with admins-only posting, plaintext. Unlike ReadOnly it is
	// permanent, and readers apply it to leaves of every age.
	KindChannel Kind = "channel"

	// KindChannelPrivate is a private channel. Older builds reject it in invite links and
	// admins refuse their joins (KindsSupported), so none reads it as an ordinary group.
	KindChannelPrivate Kind = "private-channel"
)

// KindsSupported lists every kind this build understands. Sent with a join
// request so an admin can refuse a requester that would misread its group.
var KindsSupported = []Kind{KindPublic, KindPrivate, KindChannel, KindChannelPrivate}

// IsValid returns true for the recognized group kinds.
func (k Kind) IsValid() bool { return slices.Contains(KindsSupported, k) }

// Channel reports whether only admins may post in a group of this kind.
func (k Kind) Channel() bool { return k == KindChannel || k == KindChannelPrivate }

// Private reports whether a group of this kind approves joins and
// encrypts its bodies.
func (k Kind) Private() bool { return k == KindPrivate || k == KindChannelPrivate }

// modeForKind maps a group kind onto the persisted encryption mode.
// Single place to change when a new Kind is introduced.
func modeForKind(k Kind) Mode {
	if k.Private() {
		return ModePrivate
	}
	return ModePublic
}

// kindForMode gives the Kind of a legacy record that carries only Mode.
func kindForMode(m Mode) Kind {
	if m == ModePrivate {
		return KindPrivate
	}
	return KindPublic
}

// JoinPolicy is the admission rule for a group.
type JoinPolicy string

const (
	// JoinOpen admits any unbanned PK at once. The request still happens, since it adds the
	// joiner to the roster.
	JoinOpen JoinPolicy = "open"

	// JoinApproval — the request is queued for an admin, who
	// approves or denies it. The requester polls for the outcome.
	JoinApproval JoinPolicy = "approval"
)

// PostPolicy is who may publish chat messages into a group.
type PostPolicy string

const (
	// PostAll — every member may post (minus individually muted PKs).
	PostAll PostPolicy = "all"

	// PostAdminsOnly lets only admins post, set by ReadOnly or permanently by either channel
	// kind.
	PostAdminsOnly PostPolicy = "admins"
)

// Status enumerates a Record's lifecycle, mirroring pairing.Status
// where it makes sense.
type Status string

const (
	// StatusPending means registered locally but the CXO publisher or subscriber has not
	// finished its handshake. The UI treats it as almost active.
	StatusPending Status = "pending"

	// StatusActive — owner's publisher is up, member's subscriber
	// is connected. Messages flow.
	StatusActive Status = "active"

	// StatusLeft means the member left. The record stays for re-join, and the publisher and
	// subscriber are torn down.
	StatusLeft Status = "left"

	// StatusRevoked means the owner deleted the group. The publisher is torn down and the
	// record is kept.
	StatusRevoked Status = "revoked"

	// StatusAwaitingApproval means a join request to a private group is unanswered. No session
	// is open, and the pending-join loop re-asks on a timer.
	StatusAwaitingApproval Status = "awaiting_approval"

	// StatusDenied means an admin refused. The operator may retry, but we never re-ask on our
	// own.
	StatusDenied Status = "denied"

	// StatusBanned means this PK is banned. It is terminal, and the record is kept so the UI
	// can explain why.
	StatusBanned Status = "banned"

	// StatusRemoved — member side: an admin removed this visor from the
	// group. Terminal like a ban, but a new invite can bring it back.
	StatusRemoved Status = "removed"
)

// Terminal reports whether the group is over for us, so no session opens and no reconnect
// is tried.
func (s Status) Terminal() bool {
	return s == StatusLeft || s == StatusRevoked || s == StatusDenied || s == StatusBanned || s == StatusRemoved
}

// Role distinguishes the operator's relationship to this group.
type Role string

const (
	// RoleOwner — this visor publishes the feed. Outgoing messages
	// go straight to Publisher.Put.
	RoleOwner Role = "owner"

	// RoleMember publishes to its own feed and follows those of the other members.
	RoleMember Role = "member"
)

// Record is the persisted form of a group, the same for owner and member except Role.
type Record struct {
	// ID is the group's UUID. Used as the bbolt bucket key.
	ID string `json:"id"`

	// Name is for display, not identity. The founder may change it (Manager.Rename) and others
	// learn it via Manager.RefreshMeta.
	Name string `json:"name"`

	// Avatar is encoded image bytes, AvatarMime the decoded format, capped at
	// profile.MaxAvatarBytes to fit a probe frame. The founder sets it, members mirror it.
	Avatar     []byte `json:"avatar,omitempty"`
	AvatarMime string `json:"avatar_mime,omitempty"`

	// OwnerPK is the immutable founder's PK and recovery anchor. Roster authority is on
	// Admins, and every member publishes their own feed.
	OwnerPK cipher.PubKey `json:"owner_pk"`

	// Admins have roster authority. OwnerPK is always an admin, listed or not (see
	// AdministeredBy), and PromoteAdmin and DemoteAdmin never remove it.
	Admins []cipher.PubKey `json:"admins,omitempty"`

	// AdmissionPKs are invite-named admins to re-ask while a join is queued. Never merge them
	// into Admins, since they are unverified and Admins is roster authority.
	AdmissionPKs []cipher.PubKey `json:"admission_pks,omitempty"`

	// Port is the owner publisher's DMSG port, chosen at create time and carried in the invite.
	Port uint16 `json:"port"`

	// Mode drives whether AESKey exists and bodies are encrypted. It is derived from Kind and
	// kept for older binaries and links.
	Mode Mode `json:"mode"`

	// Kind decides admission and encryption. EnsureKind fills it from Mode on read, so callers
	// never see it empty.
	Kind Kind `json:"kind,omitempty"`

	// Banned PKs lose their allowlist seat and membership, are refused at join, and have their
	// leaves dropped by readers. Admin-authored and gossiped.
	Banned []cipher.PubKey `json:"banned,omitempty"`

	// Muted PKs may read but not post. A member owns their feed, so it is enforced reader-side
	// by dropping their msgs/ leaves, plus a local composer lock.
	Muted []cipher.PubKey `json:"muted,omitempty"`

	// MutedSince is when each mute began, by PK hex, because mutes are forward-only. A missing
	// entry is the zero time. Bans do not use it.
	MutedSince map[string]time.Time `json:"muted_since,omitempty"`

	// ReadOnly suspends posting for non-admins, enforced reader-side like Muted.
	ReadOnly bool `json:"read_only,omitempty"`

	// JoinPoWBits is the join proof of work in leading zero bits. It is per admin and not
	// gossiped. Read it through JoinPoWRequired(), which applies the default.
	JoinPoWBits uint8 `json:"join_pow_bits,omitempty"`

	// JoinPoWConfigured tells a chosen zero from a record predating the setting, or the
	// default would turn itself back on.
	JoinPoWConfigured bool `json:"join_pow_configured,omitempty"`

	// PeerBackfillDisabled limits history serving to admins, gossiped. It is negative so zero
	// means enabled. Read it through PeerBackfillEnabled().
	PeerBackfillDisabled bool `json:"peer_backfill_disabled,omitempty"`

	// Listed opts the group into this visor's catalog, so anyone with the host PK can find it.
	// It is off by default and local, not gossiped.
	Listed bool `json:"listed,omitempty"`

	// ReadOnlySince is when read-only began, so the reader gate does not hide older messages.
	ReadOnlySince time.Time `json:"read_only_since,omitempty"`

	// RemovedMessages lists admin deletes, newest last, capped at RemovedMessagesCap. Gossiped
	// through ModOpMessageRemove (message_remove.go).
	RemovedMessages []RemovedMessage `json:"removed_messages,omitempty"`

	// PinnedMessages holds the latest pin or unpin of each message, capped at pinRecordsCap.
	// Read through Pins(). Gossiped via ModOpMessagePin and Unpin (message_pin.go).
	PinnedMessages []PinnedMessage `json:"pinned_messages,omitempty"`

	// MemberPermissions are non-admin rights, valid once MemberPermissionsSet. Read them
	// through Permissions(). Gossiped through ModOpPermissions (permissions.go).
	MemberPermissions    MemberPermissions `json:"member_permissions,omitempty"`
	MemberPermissionsSet bool              `json:"member_permissions_set,omitempty"`
	SlowModeSec          uint32            `json:"slow_mode_sec,omitempty"`
	PermissionsSince     time.Time         `json:"permissions_since,omitempty"`

	// NameSetAt is when the name last changed through ModOpGroupInfo, so
	// an older rename arriving late does not undo a newer one.
	NameSetAt time.Time `json:"name_set_at,omitempty"`

	// AESKey is the current 32-byte key, set iff ModePrivate. It is memory only, the store
	// writes AESKeySealed, and the tag keeps old records readable (store_seal.go).
	AESKey []byte `json:"aes_key,omitempty"`

	// AESKeySealed is AESKey encrypted under a key from the visor's secret key, on disk only.
	// The store fills it, so never set it by hand.
	AESKeySealed []byte `json:"aes_key_sealed,omitempty"`

	// KeyEpoch numbers the AESKey generation. Zero is the creation key and what pre-rotation
	// records carry.
	KeyEpoch uint64 `json:"key_epoch,omitempty"`

	// KeyIssuedAt is the IssuedAt of the KeyMutation that delivered AESKey, to settle
	// same-epoch rotation races. Zero for the create-time key.
	KeyIssuedAt time.Time `json:"key_issued_at,omitempty"`

	// KeyRing holds superseded keys, newest first, so earlier messages still open
	// (keyring.go).
	KeyRing []GroupKey `json:"key_ring,omitempty"`

	// Members is every allowlisted PK. It drives Publisher.SetAllowlist on the owner and is
	// display-only on members.
	Members []cipher.PubKey `json:"members"`

	// Role tells lifecycle code whether to manage a Publisher
	// (owner) or a Subscriber (member).
	Role Role `json:"role"`

	// MutationSeen is the newest applied IssuedAt per "<r|a|m>:<pkHex|group>", so a replayed
	// leaf cannot undo an admin. It is never pruned (replay_guard.go).
	MutationSeen map[string]time.Time `json:"mutation_seen,omitempty"`

	Status        Status    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	JoinedAt      time.Time `json:"joined_at"`
	LastMessageAt time.Time `json:"last_message_at,omitempty"`
}

// FoundedBy reports whether pk is the founder (OwnerPK), who is always an admin and cannot
// be demoted.
func (r Record) FoundedBy(pk cipher.PubKey) bool {
	return r.OwnerPK == pk
}

// AdministeredBy reports whether pk is the founder or in Admins. The founder check is
// unconditional so legacy records with nil Admins work.
func (r Record) AdministeredBy(pk cipher.PubKey) bool {
	if r.FoundedBy(pk) {
		return true
	}
	return slices.Contains(r.Admins, pk)
}

// AdmissionTargets returns the PKs to re-ask, founder, then invite admins, then learned
// admins, without self. The first ask uses Invite.AdmissionTargets.
func (r Record) AdmissionTargets(self cipher.PubKey) []cipher.PubKey {
	return admissionOrder(r.OwnerPK, self, r.AdmissionPKs, r.Admins)
}

// EnsureFounderInAdmins puts the founder in Admins. The store calls it on read and manager
// ops after changing Admins. It is idempotent.
func (r *Record) EnsureFounderInAdmins() {
	if r.OwnerPK == (cipher.PubKey{}) {
		return
	}
	if slices.Contains(r.Admins, r.OwnerPK) {
		return
	}
	r.Admins = append([]cipher.PubKey{r.OwnerPK}, r.Admins...)
}

// EnsureKind fills an empty Kind from Mode. The store calls it on read. It is idempotent.
func (r *Record) EnsureKind() {
	if r.Kind == "" {
		r.Kind = kindForMode(r.Mode)
	}
}

// Encrypted reports whether bodies are AES-GCM sealed. Every encrypt and decrypt site
// should use it.
func (r Record) Encrypted() bool { return r.Mode == ModePrivate }

// JoinPolicy returns the admission rule implied by this group's Kind.
func (r Record) JoinPolicy() JoinPolicy {
	if r.Kind == "" {
		// An unnormalized record must not fall through to the open default.
		return policyForKind(kindForMode(r.Mode))
	}
	return policyForKind(r.Kind)
}

// Policy returns the admission rule for this kind, for callers with no Record.
func (k Kind) Policy() JoinPolicy { return policyForKind(k) }

// policyForKind maps a kind to its admission rule. Only private kinds queue, since a
// channel restricts publishing, not reading.
func policyForKind(k Kind) JoinPolicy {
	if k.Private() {
		return JoinApproval
	}
	return JoinOpen
}

// PostPolicy returns who may publish now. Channels are always admins-only, and ReadOnly
// is a live toggle, so it is computed.
func (r Record) PostPolicy() PostPolicy {
	if r.Channel() || r.ReadOnly {
		return PostAdminsOnly
	}
	return PostAll
}

// ErrKindImmutable is returned by the store when a write would change an
// existing group's Kind.
var ErrKindImmutable = errors.New("group: a group's kind cannot be changed after it is created")

// checkKindStable rejects changing a group's Kind, including to empty, which would reopen
// a channel as public. An empty prev is a legacy record being normalized.
func checkKindStable(id string, prev, next Kind) error {
	if prev == "" || prev == next {
		return nil
	}
	if next == "" {
		return fmt.Errorf("%w: %s is %q and the write carried no kind", ErrKindImmutable, id, prev)
	}
	return fmt.Errorf("%w: %s is %q and cannot become %q", ErrKindImmutable, id, prev, next)
}

// statusAfterWrite is the status a write of next over prev stores. Revoked
// stays revoked, so a write built on a read from before Delete cannot undo it.
func statusAfterWrite(prev, next Status) Status {
	if prev == StatusRevoked {
		return StatusRevoked
	}
	return next
}

// Channel reports whether this is a broadcast channel. It needs no Mode fallback, since
// legacy records predate channels.
func (r Record) Channel() bool { return r.Kind.Channel() }

// JoinPoWRequired returns the difficulty a join request must meet, the admin's setting or
// the package default.
func (r Record) JoinPoWRequired() uint8 {
	if !r.JoinPoWConfigured {
		return DefaultJoinPoWBits
	}
	return clampJoinPoWBits(r.JoinPoWBits)
}

// PeerBackfillEnabled reports whether any member may serve history. It is always false for
// a channel, where non-admins have nothing of their own to serve.
func (r Record) PeerBackfillEnabled() bool {
	if r.Channel() {
		return false
	}
	return !r.PeerBackfillDisabled
}

// Bans reports whether pk is barred from this group.
func (r Record) Bans(pk cipher.PubKey) bool { return containsPK(r.Banned, pk) }

// Mutes reports whether pk is individually muted. It ignores ReadOnly, so use CanPost.
func (r Record) Mutes(pk cipher.PubKey) bool { return containsPK(r.Muted, pk) }

// MuteEffectiveFrom returns when pk's mute began. Zero time for a PK
// that isn't muted, or for a mute recorded without a timestamp.
func (r Record) MuteEffectiveFrom(pk cipher.PubKey) time.Time {
	if r.MutedSince == nil {
		return time.Time{}
	}
	return r.MutedSince[pk.Hex()]
}

// Why PostBlock says pk may not post. Stable, so a client can show the
// reason in its own language instead of CanPost's English.
const (
	PostBlockBanned   = "banned"
	PostBlockRemoved  = "removed"
	PostBlockMuted    = "muted"
	PostBlockChannel  = "channel"
	PostBlockReadOnly = "read_only"
)

var postBlockReasons = map[string]string{
	PostBlockBanned:   "you are banned from this group",
	PostBlockRemoved:  "an admin removed you from this group",
	PostBlockMuted:    "you are restricted from sending messages in this group",
	PostBlockChannel:  "this is a channel — only admins can post",
	PostBlockReadOnly: "this group is read-only — only admins can send messages",
}

// CanPost reports whether pk may post now, and if not a human reason, which the UI and
// send errors show verbatim.
func (r Record) CanPost(pk cipher.PubKey) (bool, string) {
	block := r.PostBlock(pk)
	return block == "", postBlockReasons[block]
}

// PostBlock is the code for why pk may not post, or "". Admins are exempt from ReadOnly
// but not from a mute, and a ban outranks all.
func (r Record) PostBlock(pk cipher.PubKey) string {
	switch {
	case r.Bans(pk):
		return PostBlockBanned
	case r.Status == StatusRemoved:
		return PostBlockRemoved
	case r.Mutes(pk):
		return PostBlockMuted
	case r.Channel() && !r.AdministeredBy(pk):
		return PostBlockChannel
	case r.ReadOnly && !r.AdministeredBy(pk):
		return PostBlockReadOnly
	default:
		return ""
	}
}

// Message is the on-feed form of a chat entry. ModePrivate puts the body in Ciphertext
// and Nonce instead of Text.
type Message struct {
	// SenderPK identifies which member sent this. Required.
	SenderPK cipher.PubKey `json:"sender_pk"`

	// TS is the sender's wall-clock. Used for ordering display and
	// for the per-feed last-50 history seed.
	TS time.Time `json:"ts"`

	// Text is the plaintext body for ModePublic groups. Empty for
	// ModePrivate (use Ciphertext+Nonce instead).
	Text string `json:"text,omitempty"`

	// Ciphertext and Nonce carry the AES-GCM body. Nonce must never repeat for a key.
	Ciphertext []byte `json:"ciphertext,omitempty"`
	Nonce      []byte `json:"nonce,omitempty"`

	// Signature is the sender's secp256k1 signature (signing.go), so admins cannot tamper.
	// Zero is an unsigned legacy leaf, accepted only on the named sender's own feed.
	Signature cipher.Sig `json:"signature,omitempty"`
}
