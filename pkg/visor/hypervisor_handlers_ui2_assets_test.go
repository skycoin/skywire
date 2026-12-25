package visor

import (
	"io/fs"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	ui2AssetRefRE = regexp.MustCompile(`<(?:script|img)\b[^>]*\bsrc="([^"]+)"|<link\b[^>]*\bhref="([^"]+)"`)
	ui2CSSURLRE   = regexp.MustCompile(`url\(['"]?([^'")]+)['"]?\)`)
	ui2BaseRE     = regexp.MustCompile(`<base href="([^"]*)"`)
)

// TestUI2AssetsWithoutAngular renders every ui2 page and fails when a page or
// its CSS loads a file that is not embedded with ui2, or anything under the
// old Angular assets/ tree.
func TestUI2AssetsWithoutAngular(t *testing.T) {
	h, pk := newUI2WithoutAngular(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	pages := []string{"/", "/uptime", "/services", "/rewards", "/resources", "/transports", "/network", "/settings",
		"/visors/" + pk.Hex() + "/apps/catalog", "/visors/" + pk.Hex() + "/info?embed=1",
		"/visors/" + pk.Hex() + "/vpn/status", "/visors/" + pk.Hex() + "/vpn/servers/public",
		"/visors/" + pk.Hex() + "/vpn/servers/history", "/visors/" + pk.Hex() + "/vpn/settings",
		"/visors/" + pk.Hex() + "/chat?embed=1&join=" + url.QueryEscape("skychat://"+pk.Hex()+"/1b4e28ba-2fa1-11d2-883f-0016d3cca427")}
	for _, tab := range ui2.VisorTabs {
		pages = append(pages, "/visors/"+pk.Hex()+"/"+tab.Seg)
	}
	loaded := map[string]bool{}
	for _, page := range pages {
		ui2PageAssetsCheck(t, srv.URL, page, loaded)
	}
	for _, name := range []string{"ui2.css", "htmx.min.js", "ui2.js", "skywire-icon.png",
		"MaterialIcons-Regular.woff2", "skycoin-regular-webfont.woff2"} {
		require.True(t, loaded["/static/"+name], "no page loaded %s", name)
	}

	// The built-in wallet takes its files from below its own mount: skycoin's
	// pages, their static files and the cipher.
	walletLoaded := map[string]bool{}
	for _, page := range []string{"/wallet/pages/", "/wallet/pages/history", "/wallet/pages/settings", "/wallet/pages/outputs",
		"/wallet/pages/tx", "/wallet/pages/hw", "/wallet/pages/bw/new", "/wallet/pages/bw/load", "/wallet/pages/bw/wallet?id=x",
		"/wallet/pages/bw/send?id=x", "/wallet/pages/bw/app-password"} {
		walletPagesAssetsCheck(t, srv.URL, page, walletLoaded)
	}
	for _, name := range []string{"static/bw.js", "static/htmx.min.js", "assets/scripts/wasm_exec.js", "static/favicon.ico", "static/icon-192.png"} {
		require.True(t, walletLoaded["/wallet/pages/"+name], "no wallet page loaded %s", name)
	}

	// The login page shows only while auth is on.
	authSrv, _ := newUI2AuthServer(t)
	ui2PageAssetsCheck(t, authSrv.URL, "/login", map[string]bool{})
}

// newUI2WithoutAngular is the ui2 pages and the root handler of a hypervisor
// over a mock visor.
func newUI2WithoutAngular(t *testing.T) (http.Handler, cipher.PubKey) {
	t.Helper()
	hv := newUI2Hypervisor(t)
	r := httputil.NewRouter()
	hv.ui2Routes(r)
	r.Handle("/wallet/{rest...}", hv.walletHandler())
	r.Handle("/{rest...}", hv.uiHandler())
	return r, hv.c.PK
}

// newUI2Hypervisor is a hypervisor whose own visor is a mock.
func newUI2Hypervisor(t *testing.T) *Hypervisor {
	t.Helper()
	// Some pages read the hypervisor's own visor directly, so it needs a
	// config and the parts of a Visor that Summary reads.
	common, err := visorconfig.NewCommon(nil, "", nil)
	require.NoError(t, err)
	v := &Visor{
		conf:                      visorconfig.MakeBaseConfig(common, false, &deployment.Services{}, nil),
		opts:                      Options{NoCSRF: true},
		initLock:                  new(sync.RWMutex),
		log:                       logging.MustGetLogger("test"),
		survey:                    surveyState{mu: new(sync.RWMutex)},
		isServicesHealthy:         newInternalHealthInfo(),
		isUptimeTrackerHealthy:    newInternalHealthInfo(),
		isAutoconnectHealthy:      newInternalHealthInfo(),
		isTransportabilityHealthy: newInternalHealthInfo(),
	}
	v.conf.LocalPath = filepath.Join(t.TempDir(), "local")
	pk, api, err := visorapi.NewMockRPCClient(rand.New(rand.NewSource(1)), 3, 3) //nolint:gosec
	require.NoError(t, err)
	hv := &Hypervisor{
		c:        visorconfig.HypervisorConfig{PK: pk},
		visor:    v,
		mu:       new(sync.RWMutex),
		selfConn: Conn{API: api},
		logger:   logging.MustGetLogger("test"),
	}
	hv.visor.wasmModuleOnce.Do(func() {})
	return hv
}

// walletPagesAssetsCheck renders a built-in wallet page and fetches every
// file it loads, which must come from below /wallet/pages/.
func walletPagesAssetsCheck(t *testing.T, root, page string, loaded map[string]bool) {
	t.Helper()
	code, body := ui2Do(t, ui2Req(t, http.MethodGet, root+page, "", ""))
	require.Equal(t, http.StatusOK, code, page)
	base := ui2BaseRE.FindStringSubmatch(body)
	require.NotNil(t, base, "%s has no <base>", page)
	from, err := url.Parse(root + page)
	require.NoError(t, err)
	from = from.ResolveReference(&url.URL{Path: base[1]})
	refs := ui2AssetRefRE.FindAllStringSubmatch(body, -1)
	require.NotEmpty(t, refs, page)
	for _, m := range refs {
		u, err := from.Parse(m[1] + m[2])
		require.NoError(t, err)
		if loaded[u.Path] {
			continue
		}
		loaded[u.Path] = true
		require.Equal(t, root, u.Scheme+"://"+u.Host, "%s loads %s from elsewhere", page, u)
		require.True(t, strings.HasPrefix(u.Path, "/wallet/pages/"), "%s loads %s from outside the wallet", page, u.Path)
		code, _ := ui2Do(t, ui2Req(t, http.MethodGet, u.String(), "", ""))
		require.Equal(t, http.StatusOK, code, "%s loads %s", page, u.Path)
	}
}

// ui2PageAssetsCheck renders page and checks every file it loads.
func ui2PageAssetsCheck(t *testing.T, root, page string, loaded map[string]bool) {
	t.Helper()
	code, body := ui2Do(t, ui2Req(t, http.MethodGet, root+page, "", ""))
	require.Equal(t, http.StatusOK, code, page)
	base := ui2BaseRE.FindStringSubmatch(body)
	require.NotNil(t, base, "%s has no <base>", page)
	from, err := url.Parse(root + page)
	require.NoError(t, err)
	from = from.ResolveReference(&url.URL{Path: base[1]})
	refs := ui2AssetRefRE.FindAllStringSubmatch(body, -1)
	require.NotEmpty(t, refs, page)
	for _, m := range refs {
		ui2AssetCheck(t, root, page, from, m[1]+m[2], loaded)
	}
}

// ui2AssetCheck fetches ref, seen on page, and the files a stylesheet names.
func ui2AssetCheck(t *testing.T, root, page string, from *url.URL, ref string, loaded map[string]bool) {
	t.Helper()
	u, err := from.Parse(ref)
	require.NoError(t, err)
	if loaded[u.Path] {
		return
	}
	loaded[u.Path] = true
	require.Equal(t, root, u.Scheme+"://"+u.Host, "%s loads %s from elsewhere", page, ref)
	require.NotContains(t, u.Path, "/assets/", "%s loads %s from the Angular tree", page, ref)
	name, ok := strings.CutPrefix(u.Path, "/static/")
	require.True(t, ok, "%s loads %s, which is not a ui2 static file", page, ref)
	_, err = fs.Stat(ui2.Static(), name)
	require.NoError(t, err, "%s loads %s, which is not embedded with ui2", page, ref)
	code, body := ui2Do(t, ui2Req(t, http.MethodGet, u.String(), "", ""))
	require.Equal(t, http.StatusOK, code, "%s loads %s", page, ref)
	if strings.HasSuffix(name, ".css") {
		for _, m := range ui2CSSURLRE.FindAllStringSubmatch(body, -1) {
			if !strings.HasPrefix(m[1], "data:") {
				ui2AssetCheck(t, root, u.Path, u, m[1], loaded)
			}
		}
	}
}
