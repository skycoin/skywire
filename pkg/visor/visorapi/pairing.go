// Package visorapi pkg/visor/visorapi/pairing.go c3-vis-core
package visorapi

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/pairing"
)

// PairInfo is the public summary of a chat pair, returned by PairList
// and used as the poll cursor for PairPoll.
type PairInfo struct {
	PeerPK        cipher.PubKey  `json:"peer_pk"`
	Status        pairing.Status `json:"status"`
	Port          uint16         `json:"port"`
	EstablishedAt time.Time      `json:"established_at"`
	LastMessageAt time.Time      `json:"last_message_at,omitempty"`

	// Epoch is the hex short-lived key the conversation seals under. Empty means still the
	// legacy static key, with weaker guarantees.
	Epoch string `json:"epoch,omitempty"`

	// ForwardSecret is true once an epoch exists, i.e. once messages
	// stop being openable with the two visors' identity keys alone.
	ForwardSecret bool `json:"forward_secret"`

	// KeyGeneration is how many ratchet keys this side minted for the pair, each retiring the
	// previous secret.
	KeyGeneration uint64 `json:"key_generation,omitempty"`
}

// PairMessage is one inbound message from the pair inbox. Outbound PairSend messages are
// not echoed.
type PairMessage struct {
	PeerPK cipher.PubKey `json:"peer_pk"`
	Text   string        `json:"text"`
	TS     time.Time     `json:"ts"`

	// ID names this message on both sides, so a client can match a delete to the message it
	// retracts.
	ID string `json:"id,omitempty"`

	// Type is empty for a chat message and pairing.MessageTypeDelete for a retraction. Clients
	// should skip unknown non-empty types.
	Type string `json:"type,omitempty"`
}

// PendingHypervisor is a peer that asked to drive this visor but is not yet
// in its hypervisor list.
type PendingHypervisor struct {
	PK          cipher.PubKey `json:"pk"`
	Fingerprint string        `json:"fingerprint"`
	FirstSeen   time.Time     `json:"first_seen"`
	LastSeen    time.Time     `json:"last_seen"`
	// Via is how the peer was noticed: "transport" (it holds a same-origin
	// transport to us) or "rpc" (it tried the transport RPC and was refused).
	Via string `json:"via"`
}

// PairCode is a one-time pairing code and when it stops working.
type PairCode struct {
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
}

// HypervisorFingerprint is the short, stable name a pending key is approved
// by: the first 40 bits of sha256(pk) as two hex groups ("a1b2c-3d4e5").
func HypervisorFingerprint(pk cipher.PubKey) string {
	sum := sha256.Sum256(pk[:])
	s := hex.EncodeToString(sum[:5])
	return s[:5] + "-" + s[5:]
}

// PairAddRequest is the input to RPC.PairAdd.
type PairAddRequest struct {
	PeerPK cipher.PubKey `json:"peer_pk"`
}

// PairSendRequest is the input to RPC.PairSend.
type PairSendRequest struct {
	PeerPK cipher.PubKey `json:"peer_pk"`
	Text   string        `json:"text"`
}

// PairDeleteRequest is the input to RPC.PairDelete.
type PairDeleteRequest struct {
	PeerPK cipher.PubKey `json:"peer_pk"`
	// ID is the message id returned by PairSend.
	ID string `json:"id"`
}

// PairPollRequest is the input to RPC.PairPoll.
type PairPollRequest struct {
	// Since is the lower bound (exclusive). Pass time.Time{} (zero)
	// to retrieve the entire current inbox window.
	Since time.Time `json:"since"`
}
