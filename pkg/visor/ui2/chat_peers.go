// Package ui2 pkg/visor/ui2/chat_peers.go c3-vis-core
package ui2

import (
	"context"
	"strconv"
	"strings"
	"time"

	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ChatPanel is a panel of the chat page that opens over the list: pairing,
// the call log, a visor's group catalog.
type ChatPanel struct {
	PK    string
	Names map[string]string
	// Err is why the panel has nothing to show, such as skychat running
	// without a visor.
	Err string

	Pairs   []ChatPair
	Invites []ChatPairInvite
	Calls   []ChatCall

	// Host is the visor whose catalog is shown, and Catalog what it lists.
	Host    string
	Catalog []visorapi.GroupCatalogEntry
}

// ChatPair is one pairing as skychat's GET /pair lists it.
type ChatPair struct {
	Peer          string    `json:"peer_pk"`
	Status        string    `json:"status"`
	EstablishedAt time.Time `json:"established_at"`
	LastMessageAt time.Time `json:"last_message_at"`
}

// chatPairNewsTrigger is when the count of pairing requests asks again.
func chatPairNewsTrigger(load bool) string {
	const again = "chat:pairs from:body, every 30s [document.visibilityState === 'visible']"
	if load {
		return "load, " + again
	}
	return again
}

// ChatPairInvite is a pairing a peer asked for, from GET /pair/invites.
type ChatPairInvite struct {
	Peer       string    `json:"peer_pk"`
	ReceivedAt time.Time `json:"received_at"`
}

// ChatCall is one row of skychat's call log, GET /calls.
type ChatCall struct {
	Peer      string    `json:"peer"`
	Outcome   string    `json:"outcome"`
	Direction string    `json:"direction"`
	Seconds   int       `json:"seconds"`
	At        time.Time `json:"at"`
}

// ChatLink is how the open direct chat reaches its peer, from skychat's
// /link: Off when that skychat has no link to report.
type ChatLink struct {
	PK, Peer   string
	Off        bool
	Ready      bool   `json:"ready"`
	Connecting bool   `json:"connecting"`
	Err        string `json:"error"`
	Network    string `json:"network"`
}

// ChatResolved is what a pasted or scanned address names, for the join
// dialog to say before the join.
type ChatResolved struct {
	PK     string
	Result *visorapi.GroupResolveResult
	Err    string
}

// NameOf is the contact or profile name of pk.
func (p ChatPanel) NameOf(pk string) string { return p.Names[pk] }

func (p ChatPanel) url(rest string) string { return VisorURL(p.PK, "chat"+rest) }

func (l ChatLink) url(rest string) string { return VisorURL(l.PK, "chat"+rest) }

func (v ChatResolved) url(rest string) string { return VisorURL(v.PK, "chat"+rest) }

// pollEvery is how often the link chip asks again: often while a dial is in
// flight, seldom once the link is up.
func (l ChatLink) pollEvery() string {
	if l.Ready || l.Err != "" {
		return "every 15s"
	}
	return "every 2s"
}

// stateText says what the link chip shows, for its title where a phone
// shows only the icon.
func (l ChatLink) stateText(ctx context.Context) string {
	switch {
	case l.Ready && l.Network != "":
		return T(ctx, "ui2.chat.link-ready-via", "network", l.Network)
	case l.Ready:
		return T(ctx, "ui2.chat.link-ready")
	case l.Err != "":
		return T(ctx, "ui2.chat.link-failed") + ": " + l.Err
	default:
		return T(ctx, "ui2.chat.link-connecting")
	}
}

// callIcon is the arrow of a call log row.
func (c ChatCall) callIcon() string {
	switch c.Outcome {
	case "Missed call":
		return "call_missed"
	case "Unanswered call":
		return "call_missed_outgoing"
	}
	if c.Direction == "in" {
		return "call_received"
	}
	return "call_made"
}

// callLength is the duration of a call that connected.
func (c ChatCall) callLength() string {
	if c.Seconds <= 0 {
		return ""
	}
	if c.Seconds < 60 {
		return strconv.Itoa(c.Seconds) + "s"
	}
	return strconv.Itoa(c.Seconds/60) + "m " + strconv.Itoa(c.Seconds%60) + "s"
}

// chatCallOutcome translates a call log outcome, which skychat writes in
// English (cmd/apps/skychat/commands/voice_missed.go).
func chatCallOutcome(ctx context.Context, outcome string) string {
	key, ok := map[string]string{"Missed call": "missed", "Unanswered call": "unanswered", "Incoming call": "incoming", "Outgoing call": "outgoing"}[outcome]
	if !ok {
		return outcome
	}
	return T(ctx, "ui2.chat.call-"+key)
}

// chatCallText translates the outcome in a call record message, which
// skychat writes as "📞 <outcome>" or "📞 <outcome> · m:ss" (voice_missed.go).
func chatCallText(ctx context.Context, text string) string {
	body, ok := strings.CutPrefix(text, "\U0001F4DE ")
	if !ok {
		return text
	}
	outcome, length, timed := strings.Cut(body, " · ")
	translated := "\U0001F4DE " + chatCallOutcome(ctx, outcome)
	if timed {
		translated += " · " + length
	}
	return translated
}

// chatPairStatus translates a pairing status.
func chatPairStatus(ctx context.Context, status string) string {
	switch status {
	case "pending", "active", "revoked":
		return T(ctx, "ui2.chat.pair-"+status)
	}
	return status
}

// PresenceOf is whether pk answered skychat's last presence probe, and
// whether there is an answer at all.
func (c Chat) PresenceOf(pk string) (online, known bool) {
	if c.Online == nil {
		return false, false
	}
	online, known = c.Online[pk]
	return online, known
}

// chatJoinPoWMax is the most join work a room may ask for.
const chatJoinPoWMax = int(skychatgroup.MaxJoinPoWBits)

// chatPairRemoveKey is the text key of the button that ends a pairing, or that
// removes one that has ended from the list.
func chatPairRemoveKey(status string) string {
	if status == "revoked" {
		return "ui2.chat.pair-forget"
	}
	return "ui2.chat.pair-remove"
}

func chatPairRemoveIcon(status string) string {
	if status == "revoked" {
		return "delete"
	}
	return "remove_circle_outline"
}
