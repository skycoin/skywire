// Package commands cmd/apps/skychat/commands/reply.go c4-app-chat
//
// Quoted replies for DMs and groups, a JSON envelope in the body carrying the parent's sender,
// time and preview, so old readers see text and new joiners see the quote.
package commands

import (
	"encoding/json"
	"strings"

	"github.com/skycoin/skywire/pkg/skychat/history"
)

// replyMeta is the reply reference carried in a message body.
type replyMeta struct {
	ToSender  string `json:"to_sender,omitempty"`  // parent sender PK hex ("" if unknown)
	ToTS      string `json:"to_ts,omitempty"`      // parent timestamp (RFC3339Nano) for scroll-to
	ToPreview string `json:"to_preview,omitempty"` // short denormalized snippet of the parent
	Text      string `json:"text"`                 // the actual reply body
}

type replyEnvelope struct {
	Reply *replyMeta `json:"skychat_reply"`
}

// encodeReplyText renders a reply as the message body a sender publishes.
func encodeReplyText(m replyMeta) (string, error) {
	b, err := json.Marshal(replyEnvelope{Reply: &m})
	return string(b), err
}

// parseReplyText detects a reply envelope in a message body. A cheap prefix +
// substring gate keeps the JSON parser off ordinary chat text.
func parseReplyText(text string) (replyMeta, bool) {
	t := strings.TrimSpace(text)
	if len(t) == 0 || t[0] != '{' || !strings.Contains(t, "skychat_reply") {
		return replyMeta{}, false
	}
	var env replyEnvelope
	if err := json.Unmarshal([]byte(t), &env); err != nil || env.Reply == nil {
		return replyMeta{}, false
	}
	return *env.Reply, true
}

// enrichReplyRow adds the reply_to_* fields to a message map. The caller sets the visible text
// key, which differs between the two read paths.
func enrichReplyRow(row map[string]any, meta replyMeta) {
	if meta.ToSender != "" {
		row["reply_to_sender"] = meta.ToSender
	}
	if meta.ToTS != "" {
		row["reply_to_ts"] = meta.ToTS
	}
	if meta.ToPreview != "" {
		row["reply_to_preview"] = meta.ToPreview
	}
}

// enrichReplyMessage turns a stored reply envelope into clean text plus the reply_to_* fields
// the browser reads on reload.
func enrichReplyMessage(m *history.Message) {
	if meta, ok := parseReplyText(m.Text); ok {
		m.Text = meta.Text
		m.ReplyToSender = meta.ToSender
		m.ReplyToTS = meta.ToTS
		m.ReplyToPreview = meta.ToPreview
	}
}
