package ui2

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestChatContactPick checks the new message view lists the contact book
// under the key field, each with its whole key and a link to its chat.
func TestChatContactPick(t *testing.T) {
	acer := "02" + strings.Repeat("a", 64)
	unnamed := "03" + strings.Repeat("b", 64)
	ctx := With(context.Background(), Page{Base: "./", Lang: "en", Skychat: true}, NewCatalog(Translations()))
	render := func(c Chat) string {
		var b strings.Builder
		require.NoError(t, ChatPage(c).Render(ctx, &b))
		return b.String()
	}

	c := Chat{PK: "02" + strings.Repeat("c", 64), Mode: "dm", Compose: true,
		Names: map[string]string{acer: "Acer"}, Contacts: map[string]bool{acer: true, unnamed: true, "03gone": false}}
	out := render(ChatOf(c, nil))
	require.Contains(t, out, `data-contact-pick data-contact-field="chat-to"`)
	require.Contains(t, out, `id="chat-to"`)
	require.NotContains(t, out, "<datalist")
	for _, pk := range []string{acer, unnamed} {
		require.Contains(t, out, `data-contact-key="`+pk+`"`)
		require.Contains(t, out, `<span class="tg-contact-pick-key mono">`+pk+`</span>`)
		require.Contains(t, out, `href="visors/`+c.PK+`/chat?mode=dm&amp;peer=`+pk+`"`)
	}
	require.NotContains(t, out, "03gone", "a removed contact is not offered")
	require.Contains(t, out, `<span class="tg-contact-pick-name">Acer</span>`)
	require.Less(t, strings.Index(out, `data-contact-key="`+acer), strings.Index(out, `data-contact-key="`+unnamed), "named contacts come first")

	c.Contacts = nil
	out = render(ChatOf(c, nil))
	require.NotContains(t, out, "data-contact-pick", "no contacts, no list")
	require.NotContains(t, out, "aria-controls=\"chat-contact-pick\"")

	c.Contacts = map[string]bool{acer: true}
	c.Compose, c.Peer = false, acer
	require.NotContains(t, render(ChatOf(c, nil)), "data-contact-pick", "an open chat has no picker")
}
