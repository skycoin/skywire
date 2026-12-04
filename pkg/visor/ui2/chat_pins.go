// Package ui2 pkg/visor/ui2/chat_pins.go c3-vis-core
package ui2

import (
	"context"
	"strconv"
	"strings"
)

// ChatPinRow is one pin in a room's pinned bar.
type ChatPinRow struct {
	Index int
	From  string
	TS    string
	Text  string
}

// PinRows are the open room's pins, newest first, with a short preview.
func (c Chat) PinRows(ctx context.Context) []ChatPinRow {
	if c.Group == nil {
		return nil
	}
	out := make([]ChatPinRow, 0, len(c.Group.Pins))
	for i, p := range c.Group.Pins {
		out = append(out, ChatPinRow{
			Index: i,
			From:  p.SenderPK.Hex(),
			TS:    strconv.FormatInt(p.TS, 10),
			Text:  chatPinPreview(ctx, p.Text),
		})
	}
	return out
}

// chatPinPreview is the line a pin shows: the text, the inner text of a
// reply or forward, or the name of a file.
func chatPinPreview(ctx context.Context, text string) string {
	if text == "" {
		return T(ctx, "ui2.chat.pin-unavailable")
	}
	if r, ok := ParseGroupReply(text); ok {
		text = r.Text
	}
	if f, ok := parseGroupForward(text); ok {
		text = f.Text
	}
	if f, ok := parseGroupFile(text); ok {
		return f.Name
	}
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 120 {
		text = string(r[:120]) + "…"
	}
	return text
}

// PinAllowed is whether this visor may pin or unpin the room message l.
func (c Chat) PinAllowed(l ChatLine) bool {
	return c.Mode == "groups" && c.Group != nil && c.Group.CanPin && l.TSNano != 0 && !l.Deleted
}

// Pinned is whether the room message l is pinned.
func (c Chat) Pinned(l ChatLine) bool {
	if c.Group == nil {
		return false
	}
	for _, p := range c.Group.Pins {
		if p.TS == l.TSNano && p.SenderPK.Hex() == l.From {
			return true
		}
	}
	return false
}

// ChatPermRow is one toggle of a room's permissions screen.
type ChatPermRow struct {
	Key string
	On  bool
}

// chatMediaKeys are the media rights, shown as one expandable row.
var chatMediaKeys = []string{"photos", "videos", "video_messages", "music", "voice_messages", "files", "links"}

// PermMedia are the media rights of the open room.
func (c Chat) PermMedia() []ChatPermRow {
	out := make([]ChatPermRow, 0, len(chatMediaKeys))
	for _, k := range chatMediaKeys {
		out = append(out, ChatPermRow{Key: k, On: c.perm(k)})
	}
	return out
}

// PermMediaOn counts the media rights members hold.
func (c Chat) PermMediaOn() int {
	n := 0
	for _, k := range chatMediaKeys {
		if c.perm(k) {
			n++
		}
	}
	return n
}

// PermRest are the rights after the media list.
func (c Chat) PermRest() []ChatPermRow {
	keys := []string{"add_members", "pin_messages", "change_info"}
	out := make([]ChatPermRow, 0, len(keys))
	for _, k := range keys {
		out = append(out, ChatPermRow{Key: k, On: c.perm(k)})
	}
	return out
}

// PermTotal is the number of member rights the permissions screen shows.
func (c Chat) PermTotal() int { return 1 + len(chatMediaKeys) + len(c.PermRest()) }

// PermOn counts the member rights members hold.
func (c Chat) PermOn() int {
	n := c.PermMediaOn()
	if c.perm("send_messages") {
		n++
	}
	for _, p := range c.PermRest() {
		if p.On {
			n++
		}
	}
	return n
}

// perm is whether members hold the right key. A visor from before member
// permissions sends none, and then members may send anything as before.
func (c Chat) perm(key string) bool {
	if c.Group == nil {
		return false
	}
	if c.Group.Permissions == nil {
		return key != "add_members" && key != "pin_messages" && key != "change_info"
	}
	return c.Group.Permissions[key]
}

// ChatSlowModes are the slow mode settings, in seconds.
var ChatSlowModes = []uint32{0, 10, 30, 60, 300, 900, 3600}

// chatSlowLabel names a slow mode setting.
func chatSlowLabel(ctx context.Context, sec uint32) string {
	switch {
	case sec == 0:
		return T(ctx, "ui2.chat.slow-off")
	case sec%3600 == 0:
		return strconv.Itoa(int(sec/3600)) + "h"
	case sec%60 == 0:
		return strconv.Itoa(int(sec/60)) + "m"
	}
	return strconv.Itoa(int(sec)) + "s"
}

// memberRules is whether the member permissions apply to this visor.
func (c Chat) memberRules() bool {
	return c.Group != nil && !c.Moderator()
}

// SendBlocked is why this visor may not send text to the open room under
// its permissions, or "".
func (c Chat) SendBlocked(ctx context.Context) string {
	if c.memberRules() && !c.perm("send_messages") {
		return T(ctx, "ui2.chat.perm-no-send")
	}
	return ""
}

// PostBlockedText is why the open room refuses this visor's posts, in the
// page language when the visor sent one of the PostBlock codes of
// pkg/skychat/group/group.go.
func (c Chat) PostBlockedText(ctx context.Context) string {
	if c.Group == nil {
		return ""
	}
	if code := c.Group.CannotPostCode; code != "" {
		key := "ui2.chat.post-blocked." + strings.ReplaceAll(code, "_", "-")
		if s := T(ctx, key); s != key {
			return s
		}
	}
	return c.Group.CannotPostReason
}

// SlowSec is the slow mode interval that applies to this visor, zero when
// none does.
func (c Chat) SlowSec() string {
	if !c.memberRules() {
		return "0"
	}
	return strconv.FormatUint(uint64(c.Group.SlowModeSec), 10)
}

// SlowWaitMs is how long this visor must wait to post, in milliseconds.
func (c Chat) SlowWaitMs() string {
	if !c.memberRules() {
		return "0"
	}
	return strconv.FormatInt(c.Group.SlowModeWaitMs, 10)
}

// ComposerHint lists what members may not send in the open room, or "".
func (c Chat) ComposerHint(ctx context.Context) string {
	if !c.memberRules() || !c.perm("send_messages") {
		return ""
	}
	var off []string
	for _, k := range chatMediaKeys {
		if !c.perm(k) {
			off = append(off, T(ctx, "ui2.chat.perm-"+k))
		}
	}
	if len(off) == 0 {
		return ""
	}
	return T(ctx, "ui2.chat.perm-hint", "kinds", strings.ToLower(strings.Join(off, ", ")))
}
