package ui2

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func renderPage(t *testing.T, p Page, render func(context.Context, *strings.Builder) error) string {
	t.Helper()
	p.Base, p.Lang = "../../../", "en"
	var b strings.Builder
	require.NoError(t, render(With(context.Background(), p, NewCatalog(Translations())), &b))
	return b.String()
}

// TestVisorTabsMoreMenu checks the More menu a tab row overflows into: a
// menu button with its aria state and one hidden item for every tab.
func TestVisorTabsMoreMenu(t *testing.T) {
	render := func(ctx context.Context, b *strings.Builder) error { return VisorLayout("pk", "chat").Render(ctx, b) }
	require.NotContains(t, renderPage(t, Page{}, render), `data-tab="files"`)
	out := renderPage(t, Page{Files: true}, render)
	require.Contains(t, out, `<div class="tab-more" data-tab-more hidden>`)
	require.Contains(t, out, `aria-haspopup="menu" aria-expanded="false" aria-controls="tab-more-menu"`)
	require.Contains(t, out, `id="tab-more-menu" role="menu" aria-label="More pages" hidden`)
	require.Equal(t, len(VisorTabs), strings.Count(out, `role="menuitem"`))
	require.Contains(t, out, `class="tab-more-item active" role="menuitem" tabindex="-1" href="visors/pk/chat"`)
	require.Equal(t, len(VisorTabs), strings.Count(out, `<a class="tab`)-strings.Count(out, `<a class="tab-more-item`))
}

// TestVisorTabsWasm drops the host-only tabs and the Rewards and Resources
// pages on a hypervisor in a browser tab, and adds the host bridge.
func TestVisorTabsWasm(t *testing.T) {
	render := func(ctx context.Context, b *strings.Builder) error { return VisorLayout("pk", "info").Render(ctx, b) }
	native := renderPage(t, Page{}, render)
	wasm := renderPage(t, Page{Wasm: true}, render)
	for _, seg := range []string{"bandwidth", "uptime", "rewards", "web-proxy", "resources", "settings"} {
		require.Contains(t, native, `data-tab="`+seg+`"`, seg)
		require.NotContains(t, wasm, `data-tab="`+seg+`"`, seg)
	}
	for _, seg := range []string{"info", "chat", "mail", "vpn", "terminal", "wallet", "logs"} {
		require.Contains(t, wasm, `data-tab="`+seg+`"`, seg)
	}
	require.NotContains(t, native, `href="hostbridge/"`)
	require.Contains(t, wasm, `class="tab" href="hostbridge/" data-tab="host-bridge"`)
	require.Contains(t, native, `<a href="rewards">`)
	require.NotContains(t, wasm, `<a href="rewards">`)
	require.NotContains(t, wasm, `<a href="resources">`)
}

// TestLayoutEmbed marks a chrome-less page for the stylesheet, and keeps the
// script that shows the chrome again when the page is not framed.
func TestLayoutEmbed(t *testing.T) {
	render := func(ctx context.Context, b *strings.Builder) error { return VisorLayout("pk", "info").Render(ctx, b) }
	require.Contains(t, renderPage(t, Page{}, render), `<html lang="en">`)
	out := renderPage(t, Page{Embed: true}, render)
	require.Contains(t, out, `<html lang="en" data-embed>`)
	require.Contains(t, out, `if(window.self===window.top)document.documentElement.removeAttribute('data-embed')`)
}

// TestChatJoinPrefilled fills the join dialog from a ?join= link and marks it
// to open, with no join sent.
func TestChatJoinPrefilled(t *testing.T) {
	addr := "skychat://02a49bc0c6b2b7a1b1b6b4ce0dbe80d8d2ffd0a6e0d1e0a0c0d6c4b0a6b8c0e8f0/1b4e28ba-2fa1-11d2-883f-0016d3cca427"
	out := renderEN(t, ChatPage(Chat{PK: "pk", Join: addr}))
	require.Contains(t, out, `aria-labelledby="chat-join-title" data-join-show>`)
	require.Contains(t, out, `value="`+addr+`" data-join-input`)
	out = renderEN(t, ChatPage(Chat{PK: "pk"}))
	require.NotContains(t, out, `data-join-show`)
	require.Contains(t, out, `value="" data-join-input`)
}
