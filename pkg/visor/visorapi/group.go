// Package visorapi pkg/visor/visorapi/group.go c3-vis-core
package visorapi

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
)

// GroupInfo is the public summary of a chat group, returned by
// GroupList and GroupGet.
type GroupInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Avatar is the group picture as a data URI, empty when unset, its MIME type validated.
	Avatar  string            `json:"avatar,omitempty"`
	OwnerPK cipher.PubKey     `json:"owner_pk"`
	Port    uint16            `json:"port"`
	Mode    skychatgroup.Mode `json:"mode"`
	// Kind is "public", "private", "channel" or "private-channel". New code should read Kind,
	// JoinPolicy and PostPolicy, not Mode.
	Kind skychatgroup.Kind `json:"kind,omitempty"`
	// JoinPolicy and PostPolicy are derived from Kind and ReadOnly, so UIs need not re-derive
	// whether someone can walk in or who may post.
	JoinPolicy skychatgroup.JoinPolicy `json:"join_policy,omitempty"`
	PostPolicy skychatgroup.PostPolicy `json:"post_policy,omitempty"`

	// Banned and Muted are the moderation lists. Banned PKs are refused at the join gate, muted
	// ones can read but not post.
	Banned []cipher.PubKey `json:"banned,omitempty"`
	Muted  []cipher.PubKey `json:"muted,omitempty"`

	// ReadOnly suspends posting for every non-admin.
	ReadOnly bool `json:"read_only,omitempty"`

	// JoinPoWBits is the proof of work a join request needs, in leading zero bits, 0 for none.
	JoinPoWBits uint8 `json:"join_pow_bits"`

	// PeerBackfill reports whether any online member may serve history to a joiner, or only
	// admins. It is positive here though the record stores the negative.
	PeerBackfill bool `json:"peer_backfill"`

	// Listed reports whether THIS visor publishes the group in its discovery catalog. It is
	// local, not gossiped. See skychatgroup.Record.Listed.
	Listed bool `json:"listed,omitempty"`

	// KeyEpoch is the current key's generation, 0 for plaintext or the create-time key, so
	// operators can see that an eviction re-keyed the group.
	KeyEpoch uint64 `json:"key_epoch,omitempty"`

	// KeyAgeSeconds is how long the current key has been in force, in seconds.
	KeyAgeSeconds int64 `json:"key_age_seconds,omitempty"`

	// KeyRotatesInSeconds is the time until the key is due for age rotation. Negative means due
	// at the next tick, zero means plaintext.
	KeyRotatesInSeconds int64 `json:"key_rotates_in_seconds,omitempty"`

	// GovernanceSealed reports that membership and moderation history is encrypted too, a
	// separate promise from message privacy. True exactly for encrypted groups.
	GovernanceSealed bool `json:"governance_sealed,omitempty"`

	// CanPost and CannotPostReason say whether this visor may post now, with banned over muted
	// over read-only precedence.
	CanPost          bool   `json:"can_post"`
	CannotPostReason string `json:"cannot_post_reason,omitempty"`
	// CannotPostCode is the reason as a stable code (banned, removed, muted,
	// channel, read_only), for a client that shows it in the user's language.
	CannotPostCode string `json:"cannot_post_code,omitempty"`

	// Permissions are the rights the group grants non-admin members, by
	// name, and SlowModeSec its slow mode interval, zero when off.
	Permissions map[string]bool `json:"permissions,omitempty"`
	SlowModeSec uint32          `json:"slow_mode_sec,omitempty"`
	// SlowModeWaitMs is how long until THIS visor may post again.
	SlowModeWaitMs int64 `json:"slow_mode_wait_ms,omitempty"`
	// CanPin, CanInvite and CanChangeInfo say whether THIS visor may pin
	// messages, make an invite link and rename the group.
	CanPin        bool `json:"can_pin,omitempty"`
	CanInvite     bool `json:"can_invite,omitempty"`
	CanChangeInfo bool `json:"can_change_info,omitempty"`
	// Pins are the pinned messages, newest first. Populated by GroupGet.
	Pins []GroupPin `json:"pins,omitempty"`

	// PendingJoins is join requests awaiting an admin, 0 for non-admins and open groups. Set by
	// GroupList and GroupGet.
	PendingJoins int `json:"pending_joins,omitempty"`
	// Admins mirrors Record.Admins, with the founder included by EnsureFounderInAdmins, so
	// clients need not add OwnerPK.
	Admins        []cipher.PubKey     `json:"admins,omitempty"`
	Members       []cipher.PubKey     `json:"members"`
	Role          skychatgroup.Role   `json:"role"`
	Status        skychatgroup.Status `json:"status"`
	CreatedAt     time.Time           `json:"created_at"`
	JoinedAt      time.Time           `json:"joined_at"`
	LastMessageAt time.Time           `json:"last_message_at,omitempty"`
	// SubscriberAlive is the live health of this visor's subscriber, set only by GroupList. See
	// group.Manager.SubscriberAlive.
	SubscriberAlive bool `json:"subscriber_alive"`

	// PeerLastInbound is last-inbound time by peer PK hex, from GroupList and GroupGet. Zero
	// means connecting, silent or untracked. Empty for owner sessions.
	PeerLastInbound map[string]time.Time `json:"peer_last_inbound,omitempty"`

	// SubDropCount counts messages dropped because a stream subscriber's channel was full. It
	// is visor-wide, and reconnect backlog replay recovers them.
	SubDropCount uint64 `json:"sub_drop_count"`

	// DeliverCount counts visor-wide inbox deliveries. Compare PeerUpdateCount (upstream) and
	// SubDropCount (downstream) to find where messages are lost.
	DeliverCount uint64 `json:"deliver_count"`

	// StreamSendCount counts successful data sends on StreamGroupMessages, visor-wide, without
	// the Subscribed sentinel. Compare with DeliverCount to find drops.
	StreamSendCount uint64 `json:"stream_send_count"`

	// PeerUpdateCount is subscriber callbacks per peer PK hex, empty for owner sessions. Zero
	// means never heard from. Compare with DeliverCount to find drops.
	PeerUpdateCount map[string]uint64 `json:"peer_update_count,omitempty"`
}

// GroupMessage is one inbound message from the group inbox. The owner's own sends are not
// echoed.
type GroupMessage struct {
	GroupID  string        `json:"group_id"`
	SenderPK cipher.PubKey `json:"sender_pk"`
	Text     string        `json:"text"`
	TS       time.Time     `json:"ts"`
	// Arrived is when the inbox took the message, strictly increasing, and GroupPoll's cursor.
	// A TS cursor would skip late backfilled messages.
	Arrived time.Time `json:"arrived,omitempty"`
}

// GroupCreateArgs is the RPC input for GroupCreate.
type GroupCreateArgs struct {
	Name string `json:"name"`

	// Kind is "public" (open, plaintext), "private" (approved, encrypted), "channel" or
	// "private-channel" (admins only post). Preferred over Mode.
	Kind skychatgroup.Kind `json:"kind,omitempty"`

	// Mode is the legacy field for older RPC clients, used only when Kind is empty. It cannot
	// name a channel.
	Mode skychatgroup.Mode `json:"mode,omitempty"`

	InitialMembers []cipher.PubKey `json:"initial_members,omitempty"`

	// DisablePeerBackfill limits history serving to admins. The zero value keeps backfill on,
	// and GroupSetPeerBackfill changes it later.
	DisablePeerBackfill bool `json:"disable_peer_backfill,omitempty"`

	// Listed opts the new group into this visor's discovery catalog. The zero value keeps it
	// unlisted, the private default (see skychatgroup.Record.Listed).
	Listed bool `json:"listed,omitempty"`
}

// ResolvedKind resolves the group type from either field, defaulting to public.
func (a GroupCreateArgs) ResolvedKind() skychatgroup.Kind {
	if a.Kind != "" {
		return a.Kind
	}
	if a.Mode == skychatgroup.ModePrivate {
		return skychatgroup.KindPrivate
	}
	return skychatgroup.KindPublic
}

// GroupJoinArgs is the RPC input for GroupJoin. Exactly one of the two
// fields is used, Invite first.
type GroupJoinArgs struct {
	// Invite is a self-contained skychat:invite:<base64url> link with port and mode, which
	// works while the host is offline.
	Invite string `json:"invite"`

	// Address is the short form skychat://<host-pk>/<group-id>. Unlike an invite it needs the
	// host reachable (see JoinByAddress), but stays correct as the group changes.
	Address string `json:"address,omitempty"`
}

// GroupResolveArgs is the RPC input for GroupResolve.
type GroupResolveArgs struct {
	// Address is a bare PK, skychat://<pk>[/<group-id>], or a skychat:invite: link, which needs
	// no round trip.
	Address string `json:"address"`
}

// GroupResolveResult describes what an address points at. Only a group ID in the address
// distinguishes a person from a channel host, so a bare PK needs no network.
type GroupResolveResult struct {
	// Target is "dm" or "group".
	Target string `json:"target"`

	// PK is the peer for a DM, the host for a group address.
	PK cipher.PubKey `json:"pk"`

	// Address is the canonical skychat:// form of what was resolved,
	// suitable for display, copying, and QR encoding.
	Address string `json:"address"`

	// Group is populated for a group address: what the group is and what
	// joining it will involve. Nil for a DM.
	Group *GroupDescriptor `json:"group,omitempty"`

	// Joined reports that this visor is already an active member, so the
	// caller should open the group rather than offer to join it.
	Joined bool `json:"joined,omitempty"`

	// Status is this visor's record status for the group, if any. "awaiting_approval" and
	// "denied" decide whether to offer "Send request".
	Status skychatgroup.Status `json:"status,omitempty"`

	// Invite carries the link back when the input was a link, for GroupJoin.
	Invite string `json:"invite,omitempty"`
}

// GroupDescriptor is the RPC shape of group.GroupDescriptor, not an alias so it can carry
// display fields the protocol type should not have.
type GroupDescriptor struct {
	ID        string                  `json:"id"`
	HostPK    cipher.PubKey           `json:"host_pk"`
	Name      string                  `json:"name"`
	Kind      skychatgroup.Kind       `json:"kind"`
	Mode      skychatgroup.Mode       `json:"mode"`
	Policy    skychatgroup.JoinPolicy `json:"policy"`
	Port      uint16                  `json:"port"`
	PoWBits   uint8                   `json:"pow_bits,omitempty"`
	ReadOnly  bool                    `json:"read_only,omitempty"`
	PriceHint string                  `json:"price_hint,omitempty"`
	Banned    bool                    `json:"banned,omitempty"`
}

// GroupSendArgs is the RPC input for GroupSend.
type GroupSendArgs struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// GroupFileKeyArgs is the RPC input for GroupFileKey: which group, and
// which attachment within it.
type GroupFileKeyArgs struct {
	ID     string `json:"id"`
	FileID string `json:"file_id"`
}

// GroupFileKeyResult has the keys for one attachment, derived per file ID so the group key
// never crosses RPC. Old keys are needed to open. See filekey.go.
type GroupFileKeyResult struct {
	// Seal is the key to encrypt a new attachment. Nil for a plaintext group, which sends files
	// as-is.
	Seal []byte `json:"seal,omitempty"`

	// Open is every key that may open an attachment, current epoch first so the common case is
	// one trial decryption.
	Open [][]byte `json:"open,omitempty"`

	// Epoch is the group's current key generation, for diagnostics.
	Epoch uint64 `json:"epoch,omitempty"`

	// Encrypted reports whether the group seals attachments, so a missing key on an encrypted
	// group is an error, not a no-op.
	Encrypted bool `json:"encrypted"`
}

// GroupJoinRequest is one entry in a group's admission queue.
type GroupJoinRequest struct {
	GroupID   string                  `json:"group_id"`
	PK        cipher.PubKey           `json:"pk"`
	Note      string                  `json:"note,omitempty"`
	AskedAt   time.Time               `json:"asked_at"`
	Status    skychatgroup.JoinStatus `json:"status"`
	DecidedAt time.Time               `json:"decided_at,omitempty"`
	DecidedBy cipher.PubKey           `json:"decided_by,omitempty"`
}

// GroupSetMetaArgs is the input for GroupSetMeta. Zero-valued halves stay
// untouched, so one call can rename, re-picture, or both.
type GroupSetMetaArgs struct {
	ID string `json:"id"`

	// Name is the new display name; empty keeps the current one.
	Name string `json:"name,omitempty"`

	// Avatar is the new picture as a data URI or bare base64, used only when SetAvatar is true.
	// An empty one then clears it.
	Avatar    string `json:"avatar,omitempty"`
	SetAvatar bool   `json:"set_avatar,omitempty"`
}

// GroupCatalogEntry is the RPC shape of a discovered group. It omits Port and PoWBits, join
// mechanics the visor handles, since callers act on Address.
type GroupCatalogEntry struct {
	ID        string                  `json:"id"`
	HostPK    cipher.PubKey           `json:"host_pk"`
	Name      string                  `json:"name"`
	Kind      skychatgroup.Kind       `json:"kind"`
	Mode      skychatgroup.Mode       `json:"mode"`
	Policy    skychatgroup.JoinPolicy `json:"policy"`
	PriceHint string                  `json:"price_hint,omitempty"`
	Address   string                  `json:"address"`
}

// GroupUnsendArgs is the RPC input for GroupUnsend. TS is the message's
// UnixNano timestamp (the value carried in the delivered message).
type GroupUnsendArgs struct {
	ID string `json:"id"`
	TS int64  `json:"ts"`
}

// GroupPinArgs is the RPC input for GroupPin: the message to pin, or with
// Pin false to unpin, by sender and UnixNano TS.
type GroupPinArgs struct {
	ID       string        `json:"id"`
	SenderPK cipher.PubKey `json:"sender_pk"`
	TS       int64         `json:"ts"`
	Pin      bool          `json:"pin"`
}

// GroupPermissionsArgs is the input of GroupSetPermissions. Set names the rights to change
// (see PermissionNames). SlowMode is off, an interval like 30s, or empty to keep.
type GroupPermissionsArgs struct {
	ID       string          `json:"id"`
	Set      map[string]bool `json:"set,omitempty"`
	SlowMode string          `json:"slow_mode,omitempty"`
}

// GroupPin is one pinned message as a client shows it.
type GroupPin struct {
	SenderPK cipher.PubKey `json:"sender_pk"`
	TS       int64         `json:"ts"`
	Text     string        `json:"text,omitempty"`
	At       time.Time     `json:"at"`
	By       cipher.PubKey `json:"by"`
}

// GroupRemoveMessageArgs is the RPC input for GroupRemoveMessage: the
// message an admin deletes for everyone, by sender and UnixNano TS.
type GroupRemoveMessageArgs struct {
	ID       string        `json:"id"`
	SenderPK cipher.PubKey `json:"sender_pk"`
	TS       int64         `json:"ts"`
}

// GroupHistoryPageArgs is the RPC input for GroupHistoryPage.
type GroupHistoryPageArgs struct {
	GroupID string `json:"group_id"`
	// Before is the exclusive upper bound — the oldest message the caller
	// already has. Zero means "the newest page".
	Before time.Time `json:"before,omitempty"`
	Limit  int       `json:"limit,omitempty"`
}

// GroupCreateResponse pairs the persisted GroupInfo with the
// freshly-encoded invite link the operator should distribute.
type GroupCreateResponse struct {
	Info   GroupInfo `json:"info"`
	Invite string    `json:"invite"`
}

// GroupAddMemberRequest is the input to RPC.GroupAddMember.
type GroupAddMemberRequest struct {
	ID    string        `json:"id"`
	NewPK cipher.PubKey `json:"new_pk"`
}

// GroupPollRequest is the input to RPC.GroupPoll.
type GroupPollRequest struct {
	Since time.Time `json:"since"`
}

// GroupWaitRequest is the input to RPC.GroupWait.
type GroupWaitRequest struct {
	Since time.Time     `json:"since"`
	Wait  time.Duration `json:"wait"`
}

// GroupSetListedRequest is the input to RPC.GroupSetListed.
type GroupSetListedRequest struct {
	ID     string `json:"id"`
	Listed bool   `json:"listed"`
}

// GroupCatalogResponse pairs the discovered entries with whether the host
// had more than it sent.
type GroupCatalogResponse struct {
	Entries   []GroupCatalogEntry `json:"entries"`
	Truncated bool                `json:"truncated,omitempty"`
}

// GroupPromoteAdminRequest is the input to RPC.GroupPromoteAdmin /
// GroupDemoteAdmin. Shape mirrors GroupAddMemberRequest.
type GroupPromoteAdminRequest struct {
	ID string        `json:"id"`
	PK cipher.PubKey `json:"pk"`
}

// GroupPeerRequest is the (group, peer) input of approve, deny, remove, ban, unban, mute
// and unmute.
type GroupPeerRequest struct {
	ID string        `json:"id"`
	PK cipher.PubKey `json:"pk"`
}

// GroupReadOnlyRequest toggles group-wide read-only.
type GroupReadOnlyRequest struct {
	ID       string `json:"id"`
	ReadOnly bool   `json:"read_only"`
}

// GroupPeerBackfillRequest toggles whether any online member may serve
// the group's history to a joiner.
type GroupPeerBackfillRequest struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// GroupJoinPoWRequest sets the join proof-of-work difficulty.
type GroupJoinPoWRequest struct {
	ID   string `json:"id"`
	Bits uint8  `json:"bits"`
}

// GroupHistoryRequest is the input shape for GroupHistory. GroupID is
// required; Limit caps the result set (0 = all).
type GroupHistoryRequest struct {
	GroupID string `json:"group_id"`
	Limit   int    `json:"limit"`
}
