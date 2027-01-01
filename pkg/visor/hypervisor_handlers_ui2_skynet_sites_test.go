package visor

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// ui2SkynetOp posts one form of the skynet tab.
func ui2SkynetOp(t *testing.T, base, op string, form url.Values) string {
	t.Helper()
	code, body := ui2HX(t, http.MethodPost, base+"/skynet/"+op, ui2Form, form.Encode())
	require.Equal(t, http.StatusOK, code, body)
	return body
}

func TestUI2SkynetSites(t *testing.T) {
	api := &ui2SkynetAPI{fwds: map[uuid.UUID]*appnet.RawTCPForwardConn{}}
	base := newUI2FakeServer(t, api)
	var visorPK cipher.PubKey
	require.NoError(t, visorPK.Set(base[strings.LastIndex(base, "/")+1:]))
	friend, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	sites := func() []visorapi.Vhost {
		require.Len(t, api.ports, 1)
		require.Equal(t, 80, api.ports[0].Port)
		return api.ports[0].Vhosts
	}

	body := ui2SkynetOp(t, base, "site-add", url.Values{"site": {"Blog"}, "aliases": {"blog.example.com, www.example.com"}, "proxy_addr": {"8080"}, "whitelist": {friend.Hex()}})
	require.Equal(t, []visorapi.Vhost{{Name: "blog", Aliases: []string{"blog.example.com", "www.example.com"}, ProxyAddr: "127.0.0.1:8080", Whitelist: []cipher.PubKey{friend}}}, sites())
	require.Contains(t, body, `href="http://blog.`+visorPK.DNSLabel()+`.skynet/"`)
	require.Contains(t, body, `href="http://blog.example.com.`+visorPK.DNSLabel()+`.skynet/"`)

	// The landing page is open whatever the whitelist, and the site has a key.
	everyone := `<span class="badge warn-text">everyone</span>`
	require.Contains(t, body, "landing page, open to everyone")
	require.NotContains(t, body, "Once you add a key, only the keys you add can.")
	require.NotContains(t, body, everyone)
	ui2SkynetOp(t, base, "site-add", url.Values{"site": {"open"}, "proxy_addr": {"8081"}})
	require.Contains(t, ui2SkynetOp(t, base, "site-save", url.Values{"site": {"open"}, "proxy_addr": {"8081"}}), everyone)
	ui2SkynetOp(t, base, "site-remove", url.Values{"site": {"open"}})

	// Settings the forms do not show stay, as a site set up on the CLI has them.
	api.ports[0].Label = "web"
	api.ports[0].Vhosts[0].Sites = []string{"shop.example.com"}
	ui2SkynetOp(t, base, "site-save", url.Values{"site": {"blog"}, "aliases": {"blog.example.com"}, "proxy_addr": {"127.0.0.1:9090"}, "preserve_host": {"1"}})
	want := visorapi.Vhost{Name: "blog", Aliases: []string{"blog.example.com"}, ProxyAddr: "127.0.0.1:9090", PreserveHost: true, Whitelist: []cipher.PubKey{friend}, Sites: []string{"shop.example.com"}}
	require.Equal(t, []visorapi.Vhost{want}, sites())
	require.Equal(t, "web", api.ports[0].Label)

	body = ui2SkynetOp(t, base, "site-whitelist-add", url.Values{"site": {"blog"}, "whitelist": {other.DNSLabel()}})
	want.Whitelist = []cipher.PubKey{friend, other}
	require.Equal(t, []visorapi.Vhost{want}, sites())
	require.Contains(t, body, "<details open>", "the settings stay open")
	ui2SkynetOp(t, base, "site-whitelist-remove", url.Values{"site": {"blog"}, "whitelist": {friend.Hex()}})
	want.Whitelist = []cipher.PubKey{other}
	require.Equal(t, []visorapi.Vhost{want}, sites())

	// Bad input changes nothing and says why.
	for _, tc := range []struct {
		op, text string
		form     url.Values
	}{
		{"site-add", "The site blog already has the name blog.", url.Values{"site": {"blog"}, "proxy_addr": {"1"}}},
		{"site-add", "The site blog already has the name blog.example.com.", url.Values{"site": {"news"}, "aliases": {"blog.example.com"}, "proxy_addr": {"1"}}},
		{"site-add", "Not a valid site name: a/b", url.Values{"site": {"a/b"}, "proxy_addr": {"1"}}},
		{"site-add", "Enter the local address", url.Values{"site": {"news"}, "proxy_addr": {"nowhere"}}},
		{"site-add", "Invalid public key: nope", url.Values{"site": {"news"}, "proxy_addr": {"1"}, "whitelist": {"nope"}}},
		{"site-save", "There is no site named news.", url.Values{"site": {"news"}, "proxy_addr": {"1"}}},
	} {
		require.Contains(t, ui2SkynetOp(t, base, tc.op, tc.form), tc.text)
		require.Equal(t, []visorapi.Vhost{want}, sites(), tc.text)
	}

	// A site of the visor's own pages has no local address to lose.
	api.ports[0].Vhosts = append(api.ports[0].Vhosts, visorapi.Vhost{Name: "landing", VisorPages: true})
	ui2SkynetOp(t, base, "site-save", url.Values{"site": {"landing"}, "aliases": {"home.example.com"}})
	require.Equal(t, visorapi.Vhost{Name: "landing", VisorPages: true, Aliases: []string{"home.example.com"}}, sites()[1])

	// The port 80 website is set and removed without the sites.
	ui2SkynetOp(t, base, "remove", url.Values{"port": {"80"}})
	require.Len(t, sites(), 2)
	api.ports = nil
	api.ports = append(api.ports, visorapi.ForwardedPort{Port: 80, HideSites: true, Vhosts: []visorapi.Vhost{want}})
	ui2SkynetOp(t, base, "ports", url.Values{"port": {"80"}, "proxy_addr": {"127.0.0.1:3000"}})
	last := api.ports[len(api.ports)-1]
	require.Equal(t, "127.0.0.1:3000", last.ProxyAddr)
	require.Equal(t, []visorapi.Vhost{want}, last.Vhosts)
	require.True(t, last.HideSites)

	api.ports = api.ports[:1]
	ui2SkynetOp(t, base, "site-remove", url.Values{"site": {"blog"}})
	require.Empty(t, sites())
}

// TestUI2SkynetSitesRemote edits the sites of a visor managed through the
// hypervisor, and leaves the hypervisor's own visor alone.
func TestUI2SkynetSitesRemote(t *testing.T) {
	own, remote := &ui2SkynetAPI{}, &ui2SkynetAPI{}
	ownPK, _ := cipher.GenerateKeyPair()
	remotePK, _ := cipher.GenerateKeyPair()
	hv := &Hypervisor{
		c:            visorconfig.HypervisorConfig{PK: ownPK},
		visor:        &Visor{conf: &visorconfig.V1{Common: &visorconfig.Common{}}, opts: Options{NoCSRF: true}},
		mu:           new(sync.RWMutex),
		selfConn:     Conn{API: own},
		remoteVisors: map[cipher.PubKey]Conn{remotePK: {API: remote}},
	}
	r := httputil.NewRouter()
	hv.ui2Routes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()

	body := ui2SkynetOp(t, srv.URL+"/visors/"+remotePK.Hex(), "site-add", url.Values{"site": {"blog"}, "proxy_addr": {"8080"}})
	require.Contains(t, body, "http://blog."+remotePK.DNSLabel()+".skynet/")
	require.Empty(t, own.ports)
	require.Len(t, remote.ports, 1)
	require.Equal(t, "blog", remote.ports[0].Vhosts[0].Name)
}

func TestUI2SkynetSitesZH(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	api := &ui2SkynetAPI{ports: []visorapi.ForwardedPort{{Port: 80, Vhosts: []visorapi.Vhost{
		{Name: "blog", ProxyAddr: "127.0.0.1:8080", Whitelist: []cipher.PubKey{pk}},
		{Name: "landing", VisorPages: true},
		{Name: "*", ProxyAddr: "127.0.0.1:80", PreserveHost: true},
	}}}}
	base := newUI2FakeServer(t, api)
	req := ui2Req(t, http.MethodGet, base+"/skynet", "", "")
	req.AddCookie(&http.Cookie{Name: ui2.LangCookie, Value: "zh", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	code, body := ui2Do(t, req)
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "命名站点")
	var visorPK cipher.PubKey
	require.NoError(t, visorPK.Set(base[strings.LastIndex(base, "/")+1:]))
	body = strings.NewReplacer(visorPK.DNSLabel(), "", pk.Hex(), "").Replace(body)
	require.Empty(t, ui2EnglishWords(body, "blog", "landing", "example", "com", "http"))
}
