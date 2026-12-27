// Package history pkg/skychat/history/history.go c3-app-chat
//
// Opt-in persistent chat history with size, rate, count, total and TTL limits against disk
// filling. Delivery is never blocked when a message cannot be stored.
package history

import (
	"errors"
	"fmt"
	"time"
)

// Message is a single chat message record.
type Message struct {
	// Peer is the PK hex of the other party in this conversation (never "self").
	// For incoming messages, Peer == Sender. For outgoing, Peer == Recipient.
	Peer string `json:"peer"`
	// From is the PK hex of who sent the message, or empty for outgoing
	// messages sent by the local visor itself.
	From string `json:"from,omitempty"`
	// Outgoing is true if this was sent by the local visor.
	Outgoing bool `json:"outgoing"`
	// Text is the message body.
	Text string `json:"text"`
	// Timestamp is the server-side receive or send time in UTC.
	Timestamp time.Time `json:"timestamp"`
	// ID is the message.Envelope.ID that replies reference. Old plain-text messages have none.
	ID string `json:"id,omitempty"`
	// ReplyTo is the ID of the quoted message, persisted so threads survive a reload.
	ReplyTo string `json:"reply_to,omitempty"`
	// Pair is whether the message went over the CXO feed of a pairing.
	Pair bool `json:"pair,omitempty"`

	// File metadata, set only for file messages. FileURL is empty for sent files, and FileID
	// lets a re-request work after a reload.
	FileID     string `json:"file_id,omitempty"`
	FileName   string `json:"file_name,omitempty"`
	FileSize   int64  `json:"file_size,omitempty"`
	FileStatus string `json:"file_status,omitempty"`
	FileURL    string `json:"file_url,omitempty"`
	// FileLimit is the size limit in bytes a "refused-size" file was over.
	FileLimit int64 `json:"file_limit,omitempty"`

	// Quoted text, filled at serve time, so a reply renders even if the quoted message is not in
	// local history. ReplyTo threads by ID.
	ReplyToSender  string `json:"reply_to_sender,omitempty"`
	ReplyToTS      string `json:"reply_to_ts,omitempty"`
	ReplyToPreview string `json:"reply_to_preview,omitempty"`

	// Forward marks, filled at serve time. ForwardFrom is a channel name, never a key or person,
	// and is often empty, so Forwarded is separate.
	Forwarded   bool   `json:"forwarded,omitempty"`
	ForwardFrom string `json:"forward_from,omitempty"`
}

// hasID reports whether id names m. A file stored before its record carried
// the transfer id as ID is named by its FileID.
func (m *Message) hasID(id string) bool {
	return m.ID == id || (m.ID == "" && m.FileID == id)
}

// GroupMessage is one group message, indexed by group ID and sender PK and kept in a
// separate bucket from 1:1 messages.
type GroupMessage struct {
	// GroupID is the group identifier this message belongs to.
	GroupID string `json:"group_id"`
	// SenderPK is the publishing member's PK hex.
	SenderPK string `json:"sender_pk"`
	// Outgoing is true if this visor was the sender.
	Outgoing bool `json:"outgoing"`
	// Text is the message body.
	Text string `json:"text"`
	// Timestamp is the message timestamp (sender-set, UTC).
	Timestamp time.Time `json:"timestamp"`
}

// Store is the persistent chat history backend.
type Store interface {
	// Append stores a message. An error, such as ErrRateLimited or ErrStorageFull, means not
	// persisted, and callers should still deliver it.
	Append(msg Message) error

	// ListByPeer returns up to limit most recent messages for a specific peer,
	// newest last. If limit <= 0, returns all.
	ListByPeer(peer string, limit int) ([]Message, error)

	// ListRecent returns up to limit most recent messages across all peers,
	// newest last.
	ListRecent(limit int) ([]Message, error)

	// DeleteByID erases the message with envelope ID from peer's conversation and reports if one
	// matched. An unknown peer or ID is not an error.
	DeleteByID(peer, id string) (bool, error)

	// DeletePeer erases peer's 1:1 conversation and returns the count, or ErrEmptyPeer. The
	// store is the durable copy, so a browser-only delete would come back.
	DeletePeer(peer string) (int, error)

	// MarkSeen notes that message id of peer arrived and reports whether it
	// was noted before. The notes outlive the messages.
	MarkSeen(peer, id string) (bool, error)

	// Seen reports whether MarkSeen noted message id of peer.
	Seen(peer, id string) (bool, error)

	// Peers returns the set of peer PKs that have any stored messages.
	Peers() ([]string, error)

	// AppendGroup stores a group message like Append, but rate limit and whitelist key on
	// GroupID.
	AppendGroup(msg GroupMessage) error

	// ListByGroup returns up to limit most recent messages for a specific
	// group, newest last. If limit <= 0, returns all.
	ListByGroup(groupID string, limit int) ([]GroupMessage, error)

	// ListGroupBefore returns up to limit messages STRICTLY OLDER than before, newest last.
	// A zero before means from the newest.
	ListGroupBefore(groupID string, before time.Time, limit int) ([]GroupMessage, error)

	// ListGroupSince returns group messages strictly after since, oldest first, or nil. The gRPC
	// StreamGroupMessages backfill uses it.
	ListGroupSince(groupID string, since time.Time) ([]GroupMessage, error)

	// Groups returns the set of group IDs that have any stored messages.
	Groups() ([]string, error)

	// DeleteGroup erases every stored message of the group and reports how
	// many there were. An unknown group is not an error; an empty one is ErrEmptyPeer.
	DeleteGroup(groupID string) (int, error)

	// DeleteGroupMessage erases the copies of one group message, by sender
	// and timestamp, whose text satisfies match.
	DeleteGroupMessage(groupID, senderPK string, ts time.Time, match func(text string) bool) (int, error)

	// Import merges another device's archive, skipping duplicates and the rate limit. Size,
	// whitelist, total and per-peer caps still apply.
	Import(msgs []Message, groups []GroupMessage) (ImportResult, error)

	// Close releases the underlying storage.
	Close() error
}

// ImportResult reports what Import did with an archive.
type ImportResult struct {
	// Messages and GroupMessages are the records actually stored.
	Messages      int `json:"messages"`
	GroupMessages int `json:"group_messages"`
	// Duplicates were already present and were skipped.
	Duplicates int `json:"duplicates"`
	// Rejected failed a limit. They are counted so that one bad record does not end a migration.
	Rejected int `json:"rejected"`
	// Expiring were stored but are past Limits.TTL and will be swept. Raise --persist-ttl to
	// keep them.
	Expiring int `json:"expiring"`
	// Evicted were dropped by the per-peer cap, oldest first. It is counted so nobody wipes the
	// old device too early.
	Evicted int `json:"evicted"`
}

// messageKey identifies a 1:1 message for dedup by envelope ID, or else by timestamp,
// direction and body.
func messageKey(m Message) string {
	if m.ID != "" {
		return "i\x00" + m.ID
	}
	dir := "in"
	if m.Outgoing {
		dir = "out"
	}
	return "t\x00" + m.Timestamp.UTC().Format(time.RFC3339Nano) + "\x00" + dir + "\x00" + m.Text
}

// groupMessageKey identifies a group message for de-duplication. Group
// records carry no ID, so the sender, the timestamp and the body are it.
func groupMessageKey(m GroupMessage) string {
	return m.SenderPK + "\x00" + m.Timestamp.UTC().Format(time.RFC3339Nano) + "\x00" + m.Text
}

// expiryCutoff is the timestamp below which a record is already doomed by the
// TTL sweep. Zero TTL means nothing expires.
func (l Limits) expiryCutoff(now time.Time) (time.Time, bool) {
	if l.TTL <= 0 {
		return time.Time{}, false
	}
	return now.Add(-l.TTL), true
}

// Limits configures the anti-abuse guardrails on the persistence layer.
// Defaults (via DefaultLimits) are conservative.
type Limits struct {
	// MaxMessageSize is the maximum byte length of the Text field.
	// Larger messages are rejected with ErrTooLarge.
	MaxMessageSize int

	// PerPeerRatePerMin caps persisted messages per peer per minute, giving ErrRateLimited.
	// Zero disables it.
	PerPeerRatePerMin int

	// PerPeerCap is the max messages stored per peer, evicted FIFO. Zero disables it.
	PerPeerCap int

	// TotalCapBytes is a soft limit across all peers. Beyond it writes fail with ErrStorageFull
	// and nothing is evicted. Zero disables it.
	TotalCapBytes int64

	// TTL is how long to keep messages before a background sweep removes
	// them. Zero disables the sweep.
	TTL time.Duration

	// WhitelistOnly persists only peers in Whitelist, rejecting others with ErrNotWhitelisted.
	// They still reach the UI.
	WhitelistOnly bool

	// Whitelist is the set of peer PKs permitted when WhitelistOnly is true.
	// The set is keyed by the PK hex string.
	Whitelist map[string]bool
}

// DefaultLimits returns conservative defaults suitable for a persistent
// skychat running on a personal visor.
func DefaultLimits() Limits {
	return Limits{
		MaxMessageSize:    4 * 1024,         // 4 KB
		PerPeerRatePerMin: 20,               // 20 msgs/min
		PerPeerCap:        500,              // 500 messages per peer
		TotalCapBytes:     10 * 1024 * 1024, // 10 MB
		TTL:               30 * 24 * time.Hour,
		WhitelistOnly:     false,
	}
}

// Validate checks that the limits are self-consistent.
func (l Limits) Validate() error {
	if l.MaxMessageSize < 0 {
		return errors.New("MaxMessageSize must be >= 0")
	}
	if l.PerPeerRatePerMin < 0 {
		return errors.New("PerPeerRatePerMin must be >= 0")
	}
	if l.PerPeerCap < 0 {
		return errors.New("PerPeerCap must be >= 0")
	}
	if l.TotalCapBytes < 0 {
		return errors.New("TotalCapBytes must be >= 0")
	}
	if l.TTL < 0 {
		return errors.New("TTL must be >= 0")
	}
	if l.WhitelistOnly && len(l.Whitelist) == 0 {
		return errors.New("WhitelistOnly is set but Whitelist is empty")
	}
	return nil
}

// Errors returned by Store.Append when a message is rejected by limits.
var (
	ErrRateLimited    = errors.New("per-peer rate limit exceeded")
	ErrTooLarge       = errors.New("message exceeds max size")
	ErrStorageFull    = errors.New("total storage cap reached")
	ErrNotWhitelisted = errors.New("peer not in whitelist")
	ErrEmptyPeer      = errors.New("peer PK is empty")
)

// String returns a one-line representation of the message.
func (m Message) String() string {
	direction := "<-"
	if m.Outgoing {
		direction = "->"
	}
	return fmt.Sprintf("[%s] %s %s %q",
		m.Timestamp.UTC().Format(time.RFC3339),
		direction,
		m.Peer,
		truncate(m.Text, 60),
	)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
