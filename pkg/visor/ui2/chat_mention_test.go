package ui2

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestGroupMentionBody(t *testing.T) {
	bob, _ := cipher.GenerateKeyPair()
	bobby, _ := cipher.GenerateKeyPair()
	picks := `[{"pk":"` + bob.Hex() + `","name":"Bob"},{"pk":"` + bobby.Hex() + `","name":"Bob Y"}]`
	got := GroupMentionBody("hi @Bob and @Bob Y, not @Bobcat or bob@Bob.", picks)
	want := "hi " + skychatgroup.MentionText(bob) + " and " + skychatgroup.MentionText(bobby) + ", not @Bobcat or bob" + skychatgroup.MentionText(bob) + "."
	require.Equal(t, want, got)
	require.Equal(t, "hi @Bob", GroupMentionBody("hi @Bob", ""))
	require.Equal(t, "hi @Bob", GroupMentionBody("hi @Bob", "not json"))
	require.Equal(t, "hi @Bob", GroupMentionBody("hi @Bob", `[{"pk":"zz","name":"Bob"}]`))
}

func TestChatMentions(t *testing.T) {
	me, _ := cipher.GenerateKeyPair()
	bob, _ := cipher.GenerateKeyPair()
	carol, _ := cipher.GenerateKeyPair()
	g := visorapi.GroupInfo{ID: "g1", Name: "room", Role: "member", Status: "active", CanPost: true, OwnerPK: bob,
		Members: []cipher.PubKey{me, bob, carol}}
	c := Chat{PK: me.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}, Voice: Voice{Off: true},
		Names: map[string]string{bob.Hex(): "Bob", me.Hex(): "Me"}, Contacts: map[string]bool{bob.Hex(): true}}
	c.Group = &c.Groups[0]
	now := time.Now()
	c.GMsgs = []visorapi.GroupMessage{
		{GroupID: "g1", SenderPK: bob, Text: "hey " + skychatgroup.MentionText(me) + " see " + skychatgroup.MentionText(carol), TS: now.Add(-time.Minute)},
		{GroupID: "g1", SenderPK: carol, Text: "plain", TS: now},
	}
	c.AllGMsgs = c.GMsgs

	ls := c.Lines(renderCtx(), now)
	require.True(t, ls[0].Mention)
	require.False(t, ls[1].Mention)

	rows := c.RoomRows()
	require.Len(t, rows[0].Mentioned, 1)
	require.Len(t, rows[0].Inbound, 2)

	out := renderEN(t, ChatPage(c))
	require.Contains(t, out, `class="tg-msg first last mention"`)
	require.Contains(t, out, `class="tg-mention me" title="`+me.Hex()+`">@Me</span>`)
	require.Contains(t, out, ">@"+chatShortKey(carol.Hex())+"</span>")
	require.NotContains(t, out, "@"+me.Hex(), "the raw key is not shown")
	require.Contains(t, out, "data-at-badge")
	require.Contains(t, out, `data-at="`)
	require.Contains(t, out, `name="mentions"`)
	require.Contains(t, out, `data-mention-pick="{&#34;pk&#34;:&#34;`+bob.Hex()+`&#34;,&#34;name&#34;:&#34;Bob&#34;}"`)
	require.Equal(t, 2, strings.Count(out, "data-mention-pick="), "this visor is not offered")

	c.Mode = "groups"
	c.AllGMsgs = c.GMsgs[:1]
	require.Equal(t, "Bob: hey @Me see @"+chatShortKey(carol.Hex()), c.RoomRows()[0].Preview)
}

func TestChatMemberContacts(t *testing.T) {
	me, _ := cipher.GenerateKeyPair()
	bob, _ := cipher.GenerateKeyPair()
	carol, _ := cipher.GenerateKeyPair()
	dave, _ := cipher.GenerateKeyPair()
	g := visorapi.GroupInfo{ID: "g1", Name: "room", Role: "member", Status: "active", OwnerPK: bob,
		Members: []cipher.PubKey{me, bob, carol, dave}}
	c := Chat{PK: me.Hex(), Mode: "groups", Groups: []visorapi.GroupInfo{g}, NamesPending: true,
		Names:    map[string]string{bob.Hex(): "Bob", carol.Hex(): "Carol from profile"},
		Contacts: map[string]bool{bob.Hex(): true}}
	c.Group = &c.Groups[0]
	out := renderEN(t, ChatRoomInfo(c))
	require.Contains(t, out, "Carol from profile")
	require.Contains(t, out, "avatar?pk="+carol.Hex())
	require.Contains(t, out, `hx-trigger="load delay:4s"`)
	// Carol and Dave are not in the contact book; Bob is and this visor is itself.
	require.Equal(t, 2, strings.Count(out, `title="Add to contacts"`))
	require.Contains(t, out, `&#34;peer&#34;:&#34;`+carol.Hex())
	require.Contains(t, out, `&#34;peer&#34;:&#34;`+dave.Hex())
	require.NotContains(t, out, `&#34;peer&#34;:&#34;`+bob.Hex())
	require.Contains(t, out, `data-label-for="`+dave.Hex()+`">`+chatShortKey(dave.Hex())+`<`)
}
