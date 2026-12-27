// Package commands cmd/apps/skychat/commands/forward.go c4-app-chat
//
// Forwarded messages, a JSON envelope in the message body, so older builds still show the text.
// It may name a source channel but never an author, and the unsigned label is only a claim.
package commands

import (
	"encoding/json"
	"strings"

	"github.com/skycoin/skywire/pkg/skychat/history"
)

// maxForwardFromLen bounds the origin label on receipt. It fits a channel name, which the
// group package caps at 64 too.
const maxForwardFromLen = 64

// forwardMeta is the forward reference in a message body. It must never get an author field.
type forwardMeta struct {
	// From is the origin channel's display name, never a key, and "" for a DM or group origin,
	// which must not be disclosed.
	From string `json:"from,omitempty"`

	// Text is the forwarded body.
	Text string `json:"text"`
}

type forwardEnvelope struct {
	Forward *forwardMeta `json:"skychat_forward"`
}

// encodeForwardText renders a forward as the message body a sender publishes.
func encodeForwardText(m forwardMeta) (string, error) {
	m.From = truncateText(m.From, maxForwardFromLen)
	b, err := json.Marshal(forwardEnvelope{Forward: &m})
	return string(b), err
}

// parseForwardText detects a forward envelope, with a cheap prefix and substring check that
// keeps the JSON parser off ordinary chat text.
func parseForwardText(text string) (forwardMeta, bool) {
	t := strings.TrimSpace(text)
	if len(t) == 0 || t[0] != '{' || !strings.Contains(t, "skychat_forward") {
		return forwardMeta{}, false
	}
	var env forwardEnvelope
	if err := json.Unmarshal([]byte(t), &env); err != nil || env.Forward == nil {
		return forwardMeta{}, false
	}
	m := *env.Forward
	// Bound on the way in too, because the sender is a peer and may send a very long label.
	m.From = truncateText(m.From, maxForwardFromLen)
	return m, true
}

// enrichForwardRow adds forward_from to a message map. The key is set even when empty so the
// browser draws the chip, and the caller sets the visible text.
func enrichForwardRow(row map[string]any, meta forwardMeta) {
	row["forwarded"] = true
	if meta.From != "" {
		row["forward_from"] = meta.From
	}
}

// enrichForwardMessage turns a stored forward envelope into clean text plus the forward fields
// the browser reads on reload.
func enrichForwardMessage(m *history.Message) {
	if meta, ok := parseForwardText(m.Text); ok {
		m.Text = meta.Text
		m.Forwarded = true
		m.ForwardFrom = meta.From
	}
}

// truncateText bounds untrusted display text at n bytes.
func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
