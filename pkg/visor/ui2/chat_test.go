package ui2

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestChatOf(t *testing.T) {
	ms, err := ParseChatHistory([]byte(`[
		{"peer":"b","outgoing":true,"text":"two","timestamp":"2026-11-11T10:00:02Z","id":"2"},
		{"peer":"a","outgoing":false,"message":"one","timestamp":"2026-11-11T10:00:01Z","id":"1"},
		{"peer":"a","outgoing":true,"text":"re","timestamp":"2026-11-11T10:00:03Z","id":"3","reply_to":"1"}]`))
	require.NoError(t, err)
	c := ChatOf(Chat{Peer: "a"}, ms)
	require.Equal(t, []string{"a", "b"}, c.Peers, "newest conversation first")
	require.Len(t, c.Msgs, 2)
	require.Equal(t, "one", c.Msgs[0].Body())
	require.Equal(t, "one", c.QuoteOf("1"))
	c = ChatOf(Chat{Peer: "new"}, ms)
	require.Equal(t, "new", c.Peers[0], "a peer picked before any message is listed")
}

func TestChatLines(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.Local)
	c := Chat{Peer: "a", Msgs: []ChatMsg{
		{Peer: "a", Text: "one", TS: now.AddDate(0, 0, -1), ID: "1"},
		{Peer: "a", Text: "two", TS: now.Add(-time.Hour), ID: "2"},
		{Peer: "a", Text: "three", TS: now.Add(-time.Hour + time.Minute), ID: "3"},
		{Peer: "a", Outgoing: true, Text: "four", TS: now, ID: "4", ReplyTo: "2"},
	}}
	ls := c.Lines(renderCtx(), now)
	require.Len(t, ls, 4)
	require.Equal(t, "Yesterday", ls[0].Day)
	require.Equal(t, "Today", ls[1].Day)
	require.Empty(t, ls[2].Day)
	require.True(t, ls[1].First)
	require.False(t, ls[1].Last, "a run continues within ten minutes")
	require.False(t, ls[2].First)
	require.True(t, ls[2].Last, "the sender changes after it")
	require.True(t, ls[3].First && ls[3].Last && ls[3].Out)
	require.Equal(t, "two", ls[3].Quote)
}

func TestChatRows(t *testing.T) {
	ms, err := ParseChatHistory([]byte(`[
		{"peer":"02aa","outgoing":false,"text":"hello","timestamp":"2026-11-11T10:00:01Z","id":"1"},
		{"peer":"02aa","outgoing":true,"text":"hi","timestamp":"2026-11-11T10:00:02Z","id":"2"},
		{"peer":"03bb","outgoing":false,"file_name":"a.png","file_url":"/files/a.png","timestamp":"2026-11-11T09:00:00Z","id":"3"}]`))
	require.NoError(t, err)
	c := ChatOf(Chat{PK: "self", Names: map[string]string{"02aa": "Alice Test"}}, ms)
	rows := c.PeerRows()
	require.Len(t, rows, 2)
	require.Equal(t, "Alice Test", rows[0].Name)
	require.Equal(t, "hi", rows[0].Preview)
	require.True(t, rows[0].Mine)
	require.Len(t, rows[0].Inbound, 1)
	require.Equal(t, "📎 a.png", rows[1].Preview)
	c.Peer = "03bb"
	c = ChatOf(c, ms)
	f := c.Lines(renderCtx(), time.Now())[0].File
	require.Equal(t, "api/visors/self/skychat/proxy/files/a.png", f.URL)
	require.Equal(t, "api/visors/self/skychat/proxy/thumb/a.png", f.Thumb)
	require.Equal(t, "AT", chatInitials("Alice Test", "02aa"))
	require.Equal(t, "BB", chatInitials("", "03bbcc"))
}

func renderCtx() context.Context {
	return With(context.Background(), Page{Base: "./", Lang: "en"}, NewCatalog(os.DirFS("../static")))
}

func TestChatRender(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	g := visorapi.GroupInfo{ID: "g1", Name: "Test room", Mode: "private", Role: "owner", Status: "active", OwnerPK: pk,
		Members: []cipher.PubKey{pk, peer}, Muted: []cipher.PubKey{peer}, CanPost: true}
	c := Chat{PK: pk.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}, Voice: Voice{Off: true}}
	c.Group = &c.Groups[0]
	c.GMsgs = []visorapi.GroupMessage{{GroupID: "g1", SenderPK: peer, Text: "hello room", TS: time.Now()}}
	c.AllGMsgs = c.GMsgs
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, "hello room")
	require.Contains(t, out, `class="tg thread-open"`)
	info := renderEN(t, ChatRoomInfo(c))
	require.Contains(t, info, "Delete room")
	require.Contains(t, info, `title="Unmute"`)
	require.Contains(t, info, "Make admin")

	c = Chat{PK: pk.Hex(), Peer: peer.Hex(), Voice: Voice{Off: true}, History: true}
	c = ChatOf(c, []ChatMsg{{Peer: peer.Hex(), Outgoing: true, Text: "hi", ID: "1", TS: time.Now()}})
	out = renderEN(t, ChatPage(c))
	require.Contains(t, out, "data-tick")
	require.Contains(t, out, `name="network"`)
}

func TestChatGroupReply(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	ts := time.Date(2026, 11, 28, 10, 0, 0, 123, time.UTC)
	parent := GroupMsgID(peer.Hex(), ts.Format(time.RFC3339Nano))
	body, err := GroupReplyBody("sure", parent, "can you check?")
	require.NoError(t, err)
	require.Contains(t, body, `"skychat_reply"`)
	require.Contains(t, body, `"to_ts":"`+ts.Format(time.RFC3339Nano)+`"`)
	_, err = GroupReplyBody("x", "nope", "")
	require.Error(t, err)

	g := visorapi.GroupInfo{ID: "g1", Name: "room"}
	c := Chat{PK: pk.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}}
	c.Group = &c.Groups[0]
	c.GMsgs = []visorapi.GroupMessage{
		{GroupID: "g1", SenderPK: peer, Text: "can you check?", TS: ts},
		{GroupID: "g1", SenderPK: pk, Text: body, TS: ts.Add(time.Minute)},
	}
	c.AllGMsgs = c.GMsgs
	ls := c.Lines(renderCtx(), ts)
	require.Equal(t, parent, ls[0].ID)
	require.Equal(t, "sure", ls[1].Text)
	require.Equal(t, "can you check?", ls[1].Quote)
	require.Equal(t, parent, ls[1].ReplyTo, "the quote finds its parent")
	require.Equal(t, "sure", c.RoomRows()[0].Preview)

	c.Notify = &ChatNotify{Enabled: true, Muted: []string{"g1"}}
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, `id="chat-notify"`)
	require.Contains(t, out, "Unmute notifications for this chat")
	require.Contains(t, out, `data-reply-preview`)
}

func TestChatEndedRooms(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	c := Chat{PK: pk.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{
		{ID: "live", Name: "live", Status: "active", Role: "member"},
		{ID: "gone", Name: "gone", Status: "left", Role: "member"},
	}}
	require.Len(t, c.RoomRows(), 1, "a left room is hidden")
	require.Equal(t, 1, c.EndedCount())
	require.Contains(t, renderEN(t, ChatList(c, false)), "Show 1 left or deleted rooms")
	c.ShowEnded = true
	require.Len(t, c.RoomRows(), 2)

	c.ShowEnded = false
	c.Group = &c.Groups[1]
	require.Len(t, c.RoomRows(), 2, "the open room lists even when it ended")
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, "Forget room")
	require.Contains(t, out, "You are no longer in this room.")
	c.Group = &c.Groups[0]
	require.Contains(t, renderEN(t, ChatPage(c)), "Leave room")
}

func TestChatGroupEnvelopes(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	ts := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	tomb, err := GroupDeleteBody(ts.Add(time.Minute).UnixNano())
	require.NoError(t, err)
	require.Equal(t, `{"skychat_delete":{"to_ts_nano":`+strconv.FormatInt(ts.Add(time.Minute).UnixNano(), 10)+`}}`, tomb)
	c := Chat{PK: pk.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{{ID: "g1", Name: "room"}}}
	c.Group = &c.Groups[0]
	c.GMsgs = []visorapi.GroupMessage{
		{GroupID: "g1", SenderPK: peer, Text: `{"skychat_file":{"id":"f1","name":"map.png","size":2048}}`, TS: ts},
		{GroupID: "g1", SenderPK: peer, Text: "oops", TS: ts.Add(time.Minute)},
		{GroupID: "g1", SenderPK: peer, Text: `{"skychat_forward":{"text":"passed on"}}`, TS: ts.Add(2 * time.Minute)},
		{GroupID: "g1", SenderPK: peer, Text: tomb, TS: ts.Add(3 * time.Minute)},
		{GroupID: "g1", SenderPK: pk, Text: "mine", TS: ts.Add(4 * time.Minute)},
	}
	c.AllGMsgs = c.GMsgs
	ls := c.Lines(renderCtx(), ts)
	require.Len(t, ls, 3, "the tombstone and the message it deletes are hidden")
	require.Equal(t, "map.png", ls[0].File.Name)
	require.Empty(t, ls[0].Text)
	require.True(t, ls[1].Forwarded)
	require.Equal(t, "passed on", ls[1].Text)
	require.Equal(t, ts.Add(4*time.Minute).UnixNano(), ls[2].TSNano)
	require.Contains(t, renderEN(t, ChatRoomLog(c)), "groups/unsend")
}

func TestChatPrivacyAndSearch(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	c := Chat{PK: pk.Hex(), Peer: peer.Hex(), Voice: Voice{Off: true}, History: true,
		Privacy: &ChatPrivacy{Approval: true, Requests: []string{peer.Hex()}}}
	c = ChatOf(c, []ChatMsg{{Peer: peer.Hex(), Text: "hello", ID: "1", TS: time.Now()}})
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, "Accept")
	require.Contains(t, out, ">request<")
	require.Contains(t, out, "Delete for me")
	c.Query = "hel"
	c.Hits = []ChatHit{{Peer: peer.Hex(), Text: "hello", TS: time.Now()}}
	hits := renderEN(t, ChatHits(c))
	require.Contains(t, hits, "1 messages found")
	require.Contains(t, hits, "peer="+peer.Hex())
}

func TestChatSenderAndRole(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	g := visorapi.GroupInfo{ID: "g1", Name: "room", Role: "member", Status: "active", Admins: []cipher.PubKey{pk}, Members: []cipher.PubKey{pk, peer}}
	c := Chat{PK: pk.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}, Voice: Voice{Off: true}}
	c.Group = &c.Groups[0]
	c.GMsgs = []visorapi.GroupMessage{{GroupID: "g1", SenderPK: peer, Text: "hi", TS: time.Now()}}
	c.AllGMsgs = c.GMsgs
	require.Equal(t, "admin", c.MyRole())
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, "· admin<")
	require.Contains(t, out, ">"+peer.Hex()[:8]+"…"+peer.Hex()[62:]+"<")
	require.Contains(t, out, `title="`+peer.Hex()+`"`)
	c.Names = map[string]string{peer.Hex(): "Bob"}
	require.Contains(t, renderEN(t, ChatRoomLog(c)), ">Bob<")
}

// An admin gets "Delete for everyone" on other members' messages, except a
// promoted admin on the founder's. A plain member gets none.
func TestChatRemoveForEveryone(t *testing.T) {
	me, _ := cipher.GenerateKeyPair()
	founder, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	now := time.Now()
	g := visorapi.GroupInfo{ID: "g1", Name: "room", Role: "member", Status: "active", OwnerPK: founder,
		Admins: []cipher.PubKey{founder, me}, Members: []cipher.PubKey{founder, me, peer}, CanPost: true}
	c := Chat{PK: me.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}, Voice: Voice{Off: true}}
	c.Group = &c.Groups[0]
	c.GMsgs = []visorapi.GroupMessage{
		{GroupID: "g1", SenderPK: peer, Text: "spam", TS: now},
		{GroupID: "g1", SenderPK: founder, Text: "rules", TS: now.Add(time.Second)},
	}
	c.AllGMsgs = c.GMsgs
	out := renderEN(t, ChatRoomLog(c))
	require.Equal(t, 1, strings.Count(out, `data-act="remove"`), "the peer's message only")
	require.Contains(t, out, `&#34;from&#34;:&#34;`+peer.Hex())
	require.Contains(t, out, "Delete this message for everyone?")

	c.Groups[0].Admins = []cipher.PubKey{founder}
	require.NotContains(t, renderEN(t, ChatRoomLog(c)), `data-act="remove"`)
}

func TestChatAvatarPick(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	c := Chat{PK: pk.Hex(), Profile: &visorapi.Profile{Name: "Me", Avatar: "data:image/png;base64,aGk="}}
	out := renderEN(t, ChatSettings(c))
	require.Contains(t, out, "data-avatar-pick")
	require.Contains(t, out, `name="avatar"`)
	require.Contains(t, out, "Remove picture")
	g := visorapi.GroupInfo{ID: "g1", Name: "room", Role: "owner", OwnerPK: pk, Status: "active"}
	c = Chat{PK: pk.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}}
	c.Group = &c.Groups[0]
	require.Contains(t, renderEN(t, ChatRoomInfo(c)), `name="action" value="avatar"`)
}

func TestChatListRows(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	now := time.Now()
	c := Chat{PK: pk.Hex(), Peer: "02new", Groups: []visorapi.GroupInfo{
		{ID: "g1", Name: "room", Status: "active", Role: "owner", LastMessageAt: now.Add(-time.Hour)},
		{ID: "g2", Name: "quiet", Status: "active", Role: "member", LastMessageAt: now.Add(-48 * time.Hour)},
	}}
	c = ChatOf(c, []ChatMsg{
		{Peer: "02aa", Text: "old", ID: "1", TS: now.Add(-3 * time.Hour)},
		{Peer: "02bb", Text: "new", ID: "2", TS: now},
	})
	ids := func() []string {
		var out []string
		for _, r := range c.ListRows() {
			out = append(out, r.ID)
		}
		return out
	}
	require.Equal(t, []string{"02new", "02bb", "g1", "02aa", "g2"}, ids(), "a chat with no message yet, then newest first")
	c.Pins = []string{"g2", "02aa"}
	require.Equal(t, []string{"g2", "02aa", "02new", "02bb", "g1"}, ids(), "pins on top in their order")
	rows := c.ListRows()
	require.True(t, rows[0].Pinned)
	require.Equal(t, "group", rows[0].Kind)
	require.Equal(t, "member", rows[0].roleAttr())
	require.Equal(t, "dm", rows[1].Kind)
	require.Empty(t, rows[1].roleAttr())
	require.Equal(t, "owner", rows[4].roleAttr())

	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, `data-folder="unread"`)
	require.Contains(t, out, `data-ctx="unpin"`)
	require.Contains(t, out, `data-kind="group" data-pinned`)
	c.Pins = nil
	require.NotContains(t, renderEN(t, ChatList(c, false)), "data-pinned")
	require.NotContains(t, renderEN(t, ChatPage(c)), `data-ctx="pin"`, "no pin items on a skychat without pins")
}

func TestChatForwardAndSelect(t *testing.T) {
	b, err := ForwardBody("hi")
	require.NoError(t, err)
	f, ok := parseGroupForward(b)
	require.True(t, ok)
	require.Equal(t, "hi", f.Text)

	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	c := Chat{PK: pk.Hex(), Peer: peer.Hex(), Voice: Voice{Off: true}, Groups: []visorapi.GroupInfo{
		{ID: "live", Name: "live", Status: "active", Role: "member"},
		{ID: "wait", Name: "wait", Status: "awaiting_approval", Role: "member"},
	}}
	c = ChatOf(c, []ChatMsg{{Peer: peer.Hex(), Outgoing: true, Text: "mine", ID: "m1", TS: time.Now()}})
	var ids []string
	for _, r := range c.ForwardRows() {
		ids = append(ids, r.ID)
	}
	require.Equal(t, []string{peer.Hex(), "live"}, ids, "no forward to a room still waiting")
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, `id="chat-msg-menu"`)
	require.Contains(t, out, `data-selbar`)
	require.Contains(t, out, `data-sel="forget"`)
	require.Contains(t, out, `data-act="delete"`)
	require.Contains(t, out, `data-fmt="# selected"`)
}

func TestChatPeerInfo(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	c := Chat{PK: pk.Hex(), Peer: peer.Hex(), Names: map[string]string{peer.Hex(): "Alice"}, Privacy: &ChatPrivacy{}, Voice: Voice{Off: true}}
	out := renderEN(t, ChatPeerInfo(c))
	require.Contains(t, out, ">Alice<")
	require.Contains(t, out, `data-copy="`+peer.Hex()+`"`)
	require.Contains(t, out, "Add to contacts")
	require.Contains(t, out, "Block")
	page := renderEN(t, ChatPage(ChatOf(c, nil)))
	require.Contains(t, page, `hx-get="visors/`+pk.Hex()+`/chat/info?peer=`+peer.Hex()+`"`)
	require.Contains(t, page, `data-down-count`)
	require.Contains(t, page, `id="chat-info"`)
}

func TestChatBridgeName(t *testing.T) {
	for in, want := range map[string]string{
		"[TG] Ann Lee: hello":                     "Ann Lee",
		"[TG] @zed: a: b":                         "@zed",
		"[TG] Ann (reply to Bob: a question): ok": "Ann",
		"hello [TG] Ann: hi":                      "",
		"[TG] no colon":                           "",
		"plain text":                              "",
	} {
		require.Equal(t, want, ChatBridgeName(in), in)
	}
}

func TestChatPeerInfoInRoom(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	owner, _ := cipher.GenerateKeyPair()
	g := &visorapi.GroupInfo{ID: "g1", Name: "Room", OwnerPK: owner, Members: []cipher.PubKey{owner, pk, peer}, Admins: []cipher.PubKey{peer}, CanPost: true}
	c := Chat{PK: pk.Hex(), Mode: "groups", Peer: peer.Hex(), Group: g, Names: map[string]string{peer.Hex(): "Alice"}}
	out := renderEN(t, ChatPeerInfo(c))
	require.Contains(t, out, ">Alice<")
	require.Contains(t, out, ">admin<")
	require.Contains(t, out, ">"+peer.Hex()+"<", "the whole key is shown")
	require.Contains(t, out, "skychat://"+peer.Hex())
	require.Contains(t, out, "Send message")
	require.Contains(t, out, `data-mention-from=`)
	require.NotContains(t, out, "Block", "a room panel has no direct chat actions")
	require.Equal(t, "owner", c.RoleOf(owner.Hex()))
	require.Equal(t, "member", c.RoleOf(pk.Hex()))

	c.Peer, c.BridgeName = owner.Hex(), "Ann Lee"
	out = renderEN(t, ChatPeerInfo(c))
	require.Contains(t, out, ">Ann Lee<")
	require.Contains(t, out, "via Telegram bridge")
	require.Contains(t, out, "Bridge visor key")
	require.NotContains(t, out, "Send message", "a direct message would reach the bridge, not the Telegram user")
	require.NotContains(t, out, "data-mention-from")

	c.GMsgs = []visorapi.GroupMessage{{GroupID: "g1", SenderPK: owner, Text: "[TG] Ann Lee: hi", TS: time.Now()}}
	log := renderEN(t, ChatRoomLog(c))
	require.Contains(t, log, `chat/info?bridge=Ann+Lee&amp;group=g1&amp;peer=`+owner.Hex())
}

func TestChatChannelOwnerPostsAsChannel(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	me, _ := cipher.GenerateKeyPair()
	g := visorapi.GroupInfo{ID: "c1", Name: "Skywire News", Role: "member", Status: "active", OwnerPK: owner, Kind: skychatgroup.KindChannel, Members: []cipher.PubKey{owner, me}}
	c := Chat{PK: me.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}, Voice: Voice{Off: true}}
	c.Group = &c.Groups[0]
	c.GMsgs = []visorapi.GroupMessage{{GroupID: "c1", SenderPK: owner, Text: "release out", TS: time.Now()}}
	c.AllGMsgs = c.GMsgs
	require.Equal(t, "Skywire News", c.SenderNameOf(owner.Hex()))
	require.Contains(t, renderEN(t, ChatRoomLog(c)), ">Skywire News<")

	g.Kind = skychatgroup.KindPublic
	c.Groups[0] = g
	require.Equal(t, "", c.SenderNameOf(owner.Hex()), "a group's owner is a member like any other")
}
