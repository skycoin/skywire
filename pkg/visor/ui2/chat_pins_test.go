package ui2

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func pinsChat(t *testing.T, role string) (Chat, time.Time) {
	t.Helper()
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	ts := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	g := visorapi.GroupInfo{
		ID: "g1", Name: "room", Role: "member", OwnerPK: peer,
		Permissions: map[string]bool{
			"send_messages": true, "photos": false, "videos": true, "video_messages": true, "music": true,
			"voice_messages": true, "files": true, "links": false, "pin_messages": true,
		},
		SlowModeSec: 30, SlowModeWaitMs: 12000, CanPin: true,
		Pins: []visorapi.GroupPin{
			{SenderPK: peer, TS: ts.UnixNano(), Text: "read the rules", At: ts},
			{SenderPK: peer, TS: ts.Add(-time.Hour).UnixNano(), Text: `{"skychat_file":{"id":"f","name":"map.png","size":1}}`, At: ts.Add(-time.Minute)},
		},
	}
	if role == "owner" {
		g.Role, g.OwnerPK = "owner", pk
	}
	c := Chat{PK: pk.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}}
	c.Group = &c.Groups[0]
	c.GMsgs = []visorapi.GroupMessage{
		{GroupID: "g1", SenderPK: peer, Text: "read the rules", TS: ts},
		{GroupID: "g1", SenderPK: peer, Text: "hello", TS: ts.Add(time.Minute)},
	}
	c.AllGMsgs = c.GMsgs
	return c, ts
}

func TestChatPinnedBarAndMenu(t *testing.T) {
	c, ts := pinsChat(t, "member")
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, `id="chat-pins"`)
	require.Contains(t, out, "Pinned message #1")
	require.Contains(t, out, "read the rules")
	require.Contains(t, out, "map.png", "a pinned file shows its name")
	require.Contains(t, out, `data-pin-jump="`+strconv.FormatInt(ts.UnixNano(), 10)+`"`)
	require.Contains(t, out, `data-act="unpin"`, "the pinned message offers unpin")
	require.Contains(t, out, `data-act="pin"`, "the other message offers pin")
	require.Contains(t, out, `data-msg-act="pin"`)

	c.Group.CanPin = false
	out = renderEN(t, ChatPage(c))
	require.NotContains(t, out, `data-act="pin"`)
	require.NotContains(t, out, `data-act="unpin"`)
}

func TestChatComposerFollowsPermissions(t *testing.T) {
	c, _ := pinsChat(t, "member")
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, `data-slow-sec="30"`)
	require.Contains(t, out, `data-slow-wait="12000"`)
	require.Contains(t, out, "Members can&#39;t send photos, links here")

	c.Group.Permissions["send_messages"] = false
	out = renderEN(t, ChatPage(c))
	require.NotContains(t, out, `id="chat-form"`)
	require.Contains(t, out, "Members can&#39;t send messages in this group")

	admin, _ := pinsChat(t, "owner")
	admin.Group.Permissions["send_messages"] = false
	out = renderEN(t, ChatPage(admin))
	require.Contains(t, out, `id="chat-form"`, "admins are exempt")
	require.Contains(t, out, `data-slow-sec="0"`)
}

func TestChatPermissionsScreen(t *testing.T) {
	c, _ := pinsChat(t, "owner")
	out := renderEN(t, ChatPermissions(c))
	require.Contains(t, out, "What can members of this group do?")
	require.Contains(t, out, "Voice messages")
	require.Contains(t, out, "Change group info")
	require.Contains(t, out, ">5/7<", "five of seven media kinds are on")
	require.Contains(t, out, `class="tg-slow-opt on" aria-checked="1"`)
	require.Contains(t, out, ">30s</button>")
	require.Contains(t, out, ">1h</button>")

	info := renderEN(t, ChatRoomInfo(c))
	require.Contains(t, info, "Permissions")
}
