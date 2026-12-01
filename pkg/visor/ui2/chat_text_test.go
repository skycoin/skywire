package ui2

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestChatLinkParts(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []ChatTextPart
	}{
		{"see https://example.com/a?b=1&c=2.", []ChatTextPart{{Text: "see "}, {Text: "https://example.com/a?b=1&c=2", URL: "https://example.com/a?b=1&c=2"}, {Text: "."}}},
		{"(https://example.com/x)", []ChatTextPart{{Text: "("}, {Text: "https://example.com/x", URL: "https://example.com/x"}, {Text: ")"}}},
		{"https://en.example.org/wiki/A_(b)", []ChatTextPart{{Text: "https://en.example.org/wiki/A_(b)", URL: "https://en.example.org/wiki/A_(b)"}}},
		{"tx [5f3a](https://explorer.example.org/tx/5f3a) ok", []ChatTextPart{{Text: "tx "}, {Text: "5f3a", URL: "https://explorer.example.org/tx/5f3a"}, {Text: " ok"}}},
		{"[x](javascript:alert(1))", []ChatTextPart{{Text: "[x](javascript:alert(1))"}}},
		{"[x](ftp://example.com/f) ftp://example.com", []ChatTextPart{{Text: "[x](ftp://example.com/f) ftp://example.com"}}},
		{"http://", []ChatTextPart{{Text: "http://"}}},
		{"<b>https://example.com/\"q</b>", []ChatTextPart{{Text: "<b>"}, {Text: "https://example.com/", URL: "https://example.com/"}, {Text: "\"q</b>"}}},
	} {
		require.Equal(t, tc.want, chatLinkParts(tc.in), tc.in)
	}
}

func TestChatBridgeSplit(t *testing.T) {
	for _, tc := range []struct{ in, name, reply, body string }{
		{"[TG] Robin Sample: hello: there", "Robin Sample", "", "hello: there"},
		{"[TG] @zed: hi", "@zed", "", "hi"},
		{"[TG] Ann (reply to Bob: f(x) is fine): yes", "Ann", "Bob: f(x) is fine", "yes"},
		{"[TG] Ann: line one\nline two", "Ann", "", "line one\nline two"},
	} {
		name, reply, body, ok := chatBridgeSplit(tc.in)
		require.True(t, ok, tc.in)
		require.Equal(t, []string{tc.name, tc.reply, tc.body}, []string{name, reply, body}, tc.in)
	}
	for _, in := range []string{"hello", "[TG] no colon", "[TG]: x"} {
		_, _, _, ok := chatBridgeSplit(in)
		require.False(t, ok, in)
	}
}

func TestChatRenderBridgedAndLinks(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	bridge, _ := cipher.GenerateKeyPair()
	g := visorapi.GroupInfo{ID: "g1", Name: "Test room", Mode: "public", Role: "owner", Status: "active", OwnerPK: pk,
		Members: []cipher.PubKey{pk, bridge}, CanPost: true}
	c := Chat{PK: pk.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}, Voice: Voice{Off: true}}
	c.Group = &c.Groups[0]
	now := time.Now()
	c.GMsgs = []visorapi.GroupMessage{
		{GroupID: "g1", SenderPK: bridge, Text: "[TG] Robin Sample: look [here](https://example.com/x) <i>", TS: now.Add(-time.Minute)},
		{GroupID: "g1", SenderPK: bridge, Text: "[TG] Kim Placeholder: hi", TS: now},
	}
	c.AllGMsgs = c.GMsgs
	ls := c.Lines(renderCtx(), now)
	require.Len(t, ls, 2)
	require.Equal(t, "Robin Sample", ls[0].Bridged)
	require.True(t, ls[1].First, "another Telegram sender starts a new run")
	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, `class="tg-badge-tg">Telegram</span>Robin Sample`)
	require.Contains(t, out, `<a class="tg-link" href="https://example.com/x" title="https://example.com/x" target="_blank" rel="noopener noreferrer">here</a>`)
	require.Contains(t, out, "&lt;i&gt;")
	require.NotContains(t, out, "[TG] Robin")
	require.Contains(t, out, "bridge=Robin", "the profile panel still gets the Telegram name")
}
