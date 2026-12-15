//go:build !mobile

package visor

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/chatpage"
)

// TestUI2Embed serves a visor page chrome-less with ?embed=1 and keeps the
// marker across the redirects a page meets, including htmx ones, which read
// it from the page that sent them.
func TestUI2Embed(t *testing.T) {
	h, pk := newUI2WithoutAngular(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	base := srv.URL + "/visors/" + pk.Hex()

	code, body := ui2Do(t, ui2Req(t, http.MethodGet, base+"/info?embed=1", "", ""))
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, ` data-embed>`)
	code, body = ui2Do(t, ui2Req(t, http.MethodGet, base+"/info", "", ""))
	require.Equal(t, http.StatusOK, code)
	require.NotContains(t, body, ` data-embed>`)

	// The desk's dashboard window and the tour hand-off open the root.
	code, body = ui2Do(t, ui2Req(t, http.MethodGet, srv.URL+"/?embed=1&tour=short", "", ""))
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, ` data-embed>`)
	require.Contains(t, body, `data-nodes`)
	require.Contains(t, body, `static/hv-tour.js?v=`)

	resp, err := ui2Client.Do(ui2Req(t, http.MethodGet, base+"?embed=1", "", ""))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	require.Equal(t, pk.Hex()+"/info?embed=1", resp.Header.Get("Location"))

	authSrv, authPK := newUI2AuthServer(t)
	req := ui2Req(t, http.MethodGet, authSrv.URL+"/visors/"+authPK.Hex()+"/info/live", "", "")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", authSrv.URL+"/visors/"+authPK.Hex()+"/info?embed=1")
	resp, err = ui2Client.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "login?embed=1", resp.Header.Get("HX-Redirect"))

	resp, err = ui2Client.Do(ui2Req(t, http.MethodGet, authSrv.URL+"/visors/"+authPK.Hex()+"/info?embed=1", "", ""))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "../../login?embed=1", resp.Header.Get("Location"))
}

// TestUI2LocalVisorAlias sends /nodes/local and its tabs to the serving
// visor's pages, relative so the /vnet/<port>/ prefix survives, with the
// query.
func TestUI2LocalVisorAlias(t *testing.T) {
	srv, _, pk := newUI2Server(t, true)
	for path, want := range map[string]string{
		"/nodes/local":                       "../visors/" + pk.Hex() + "/info",
		"/nodes/local/":                      "../../visors/" + pk.Hex() + "/info",
		"/nodes/local/mail":                  "../../visors/" + pk.Hex() + "/mail",
		"/nodes/local/apps/catalog":          "../../../visors/" + pk.Hex() + "/apps/catalog",
		"/nodes/local/chat?embed=1&join=abc": "../../visors/" + pk.Hex() + "/chat?embed=1&join=abc",
	} {
		resp, err := ui2Client.Do(ui2Req(t, http.MethodGet, srv.URL+path, "", ""))
		require.NoError(t, err, path)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusSeeOther, resp.StatusCode, path)
		require.Equal(t, want, resp.Header.Get("Location"), path)
		u, err := url.Parse(srv.URL + path)
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(u.ResolveReference(&url.URL{Path: want}).Path, "/visors/"+pk.Hex()+"/"), path)
	}
}

// TestUI2WasmTabs leaves the host-only tabs out on a hypervisor in a browser
// tab and links the host bridge page instead.
func TestUI2WasmTabs(t *testing.T) {
	h, pk := newUI2WithoutAngular(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	defer func(was bool) { ui2HypervisorWasm = was }(ui2HypervisorWasm)

	for _, wasm := range []bool{false, true} {
		ui2HypervisorWasm = wasm
		code, body := ui2Do(t, ui2Req(t, http.MethodGet, srv.URL+"/visors/"+pk.Hex()+"/info", "", ""))
		require.Equal(t, http.StatusOK, code)
		for _, seg := range []string{"rewards", "resources", "web-proxy", "settings"} {
			require.Equal(t, !wasm, strings.Contains(body, `class="tab" href="visors/`+pk.Hex()+`/`+seg+`"`), seg)
		}
		require.Contains(t, body, `class="tab" href="visors/`+pk.Hex()+`/vpn"`)
		require.Equal(t, wasm, strings.Contains(body, `href="hostbridge/"`))
		require.Equal(t, !wasm, strings.Contains(body, `<a href="rewards">`))
	}
}

// TestUI2ChatJoin opens the join dialog filled in from ?join=, for a room
// address or an invite link, and ignores anything else.
func TestUI2ChatJoin(t *testing.T) {
	h, pk := newUI2WithoutAngular(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	host, _ := cipher.GenerateKeyPair()
	addr := "skychat://" + host.Hex() + "/1b4e28ba-2fa1-11d2-883f-0016d3cca427"

	code, body := ui2Do(t, ui2Req(t, http.MethodGet, srv.URL+"/visors/"+pk.Hex()+"/chat?join="+url.QueryEscape(addr), "", ""))
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `data-join-show>`)
	require.Contains(t, body, `value="`+addr+`" data-join-input`)

	code, body = ui2Do(t, ui2Req(t, http.MethodGet, srv.URL+"/visors/"+pk.Hex()+"/chat?join="+url.QueryEscape(`"><script>`), "", ""))
	require.Equal(t, http.StatusOK, code)
	require.NotContains(t, body, `data-join-show`)
	require.Contains(t, body, `value="" data-join-input`, "nothing else is echoed")

	require.Equal(t, addr, chatpage.JoinLink(" "+addr+"\n"))
	require.Equal(t, "", chatpage.JoinLink("skychat://"+host.Hex()), "a DM address is not a room")
	require.Equal(t, "1b4e28ba-2fa1-11d2-883f-0016d3cca427", chatpage.JoinGroupID(addr))
}
