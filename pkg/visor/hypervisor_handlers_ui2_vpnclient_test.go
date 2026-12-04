package visor

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ui2VPNClientAPI is a visor whose vpn-client app records what the VPN
// pages ask of it.
type ui2VPNClientAPI struct {
	ui2FakeAPI
	vmu     sync.Mutex
	app     appserver.AppState
	env     map[string]string
	minHops uint16
	calls   []string
}

func (a *ui2VPNClientAPI) call(c string) {
	a.vmu.Lock()
	defer a.vmu.Unlock()
	a.calls = append(a.calls, c)
}

func (a *ui2VPNClientAPI) Summary() (*visorapi.Summary, error) {
	a.vmu.Lock()
	defer a.vmu.Unlock()
	app := a.app
	return &visorapi.Summary{MinHops: a.minHops, Overview: &visorapi.Overview{PublicIP: "203.0.113.5", CountryCode: "DE", Apps: []*appserver.AppState{&app}}}, nil
}

func (a *ui2VPNClientAPI) App(string) (*appserver.AppState, error) {
	a.vmu.Lock()
	defer a.vmu.Unlock()
	app := a.app
	return &app, nil
}

func (a *ui2VPNClientAPI) GetAppConnectionsSummary(string) ([]appserver.ConnectionSummary, error) {
	return []appserver.ConnectionSummary{{Latency: 42 * time.Millisecond, UploadSpeed: 1000, DownloadSpeed: 5000, BandwidthSent: 1 << 20, BandwidthReceived: 3 << 20, ConnectionDuration: 61}}, nil
}

func (a *ui2VPNClientAPI) SetAppPK(_ string, pk cipher.PubKey) error {
	a.vmu.Lock()
	a.app.Args = []string{"--srv", pk.Hex()}
	a.vmu.Unlock()
	a.call("pk")
	return nil
}

func (a *ui2VPNClientAPI) SetAppEnvBatch(_ string, env map[string]string) error {
	a.vmu.Lock()
	a.env = env
	a.vmu.Unlock()
	a.call("env")
	return nil
}

func (a *ui2VPNClientAPI) RestartApp(string) error { a.call("restart"); return nil }

func (a *ui2VPNClientAPI) StartApp(string) error {
	a.vmu.Lock()
	a.app.Status, a.app.DetailedStatus = appserver.AppStatusRunning, appserver.AppDetailedStatusRunning
	a.vmu.Unlock()
	a.call("start")
	return nil
}

func (a *ui2VPNClientAPI) StopApp(string) error {
	a.vmu.Lock()
	a.app.Status = appserver.AppStatusStopped
	a.vmu.Unlock()
	a.call("stop")
	return nil
}

func (a *ui2VPNClientAPI) SetAppDetailedStatus(string, string) error { return nil }

func (a *ui2VPNClientAPI) SetAppKillswitch(_ string, on bool) error {
	a.call("killswitch=" + map[bool]string{true: "true", false: "false"}[on])
	return nil
}

func (a *ui2VPNClientAPI) SetAppDNS(_ string, dns string) error { a.call("dns=" + dns); return nil }

func (a *ui2VPNClientAPI) SetMinHops(n uint16) error {
	a.vmu.Lock()
	a.minHops = n
	a.vmu.Unlock()
	return nil
}

func newUI2VPNClientAPI() *ui2VPNClientAPI {
	return &ui2VPNClientAPI{app: appserver.AppState{AppConfig: appserver.AppConfig{Name: "vpn-client"}}}
}

// TestUI2VPNClient walks the three VPN client pages: connect from the list,
// the live status with its graph samples, favorites and blocking, settings
// and disconnect.
func TestUI2VPNClient(t *testing.T) {
	api := newUI2VPNClientAPI()
	base := newUI2FakeServer(t, api)
	form := "application/x-www-form-urlencoded"
	srv, _ := cipher.GenerateKeyPair()

	code, body := ui2Do(t, ui2Req(t, http.MethodGet, base+"/vpn/status", "", ""))
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, "No server selected!")
	require.Contains(t, body, "data-vpn-import=")
	require.NotContains(t, body, "It appears that you are accessing the system remotely", "127.0.0.1 is local")

	code, body = ui2Do(t, ui2Req(t, http.MethodGet, base+"/vpn/servers/public", "", ""))
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, "service discovery", "no discovery in the fake hypervisor")

	// Connecting a stopped client sets the server and route options, then starts it.
	code, body = ui2HX(t, http.MethodPost, base+"/vpn/connect", form, "srv="+srv.Hex())
	require.Equal(t, http.StatusNoContent, code, body)
	require.Equal(t, []string{"pk", "env", "restart", "start"}, api.calls)
	require.Equal(t, map[string]string{"VPNMUXROUTES": "0", "VPNMINHOPS": "0"}, api.env)

	_, body = ui2HX(t, http.MethodGet, base+"/vpn/status/live", "", "")
	require.Contains(t, body, "Connected")
	require.Contains(t, body, `data-s-down="40000"`, "the default units draw speeds in bits")
	require.Contains(t, body, `data-s-lat="42"`)
	require.Contains(t, body, "0:01:01")

	code, body = ui2Do(t, ui2Req(t, http.MethodGet, base+"/vpn/servers/history", "", ""))
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, srv.Hex(), "a connected server goes into the history")

	// The start button keeps the server and passes the route options.
	api.calls = nil
	_, body = ui2HX(t, http.MethodPost, base+"/vpn/start", form, "hops=3&mux=20")
	require.Equal(t, []string{"pk", "env", "restart"}, api.calls, "a running client restarts")
	require.Equal(t, map[string]string{"VPNMUXROUTES": "8", "VPNMINHOPS": "3"}, api.env)
	require.Contains(t, body, `id="vpn-live"`)

	_, body = ui2HX(t, http.MethodPost, base+"/vpn/servers/flag", form, url.Values{"srv": {srv.Hex()}, "flag": {"Favorite"}, "view": {"favorites"}}.Encode())
	require.Contains(t, body, "Added to the favorites list.")
	require.Contains(t, body, `hx-swap-oob="true"`, "the list redraws")
	_, body = ui2HX(t, http.MethodPost, base+"/vpn/servers/edit", form, url.Values{"srv": {srv.Hex()}, "name": {"My exit"}, "note": {"fast"}}.Encode())
	require.Contains(t, body, "The change has been made.")
	_, body = ui2Do(t, ui2Req(t, http.MethodGet, base+"/vpn/servers/favorites", "", ""))
	require.Contains(t, body, "My exit")

	// Blocking the server in use stops the client.
	api.calls = nil
	_, _ = ui2HX(t, http.MethodPost, base+"/vpn/servers/flag", form, url.Values{"srv": {srv.Hex()}, "flag": {"Blocked"}}.Encode())
	require.Equal(t, []string{"stop"}, api.calls)
	code, body = ui2HX(t, http.MethodPost, base+"/vpn/connect", form, "srv="+srv.Hex())
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "blocked servers list")

	_, body = ui2HX(t, http.MethodPost, base+"/vpn/settings/dns", form, "dns=nope")
	require.Contains(t, body, "Invalid value.")
	_, body = ui2HX(t, http.MethodPost, base+"/vpn/settings/dns", form, "dns=9.9.9.9")
	require.Contains(t, body, "Changes saved.")
	_, _ = ui2HX(t, http.MethodPost, base+"/vpn/settings/killswitch", form, "on=true")
	require.Contains(t, api.calls, "dns=9.9.9.9")
	require.Contains(t, api.calls, "killswitch=true")
	_, _ = ui2HX(t, http.MethodPost, base+"/vpn/settings/min-hops", form, "hops=2")
	require.Equal(t, uint16(2), api.minHops)
	_, body = ui2HX(t, http.MethodPost, base+"/vpn/settings/units", form, "units=OnlyBytes")
	require.Contains(t, body, `value="OnlyBytes" selected`)
	_, body = ui2HX(t, http.MethodPost, base+"/vpn/settings/get-ip", form, "on=false")
	require.Contains(t, body, `aria-checked="false"`)
	code, body = ui2Do(t, ui2Req(t, http.MethodGet, base+"/vpn/settings", "", ""))
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, "Bytes for all stats")

	code, _ = ui2HX(t, http.MethodPost, base+"/vpn/stop", form, "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, appserver.AppStatusStopped, api.app.Status)
}

// TestUI2VPNClientImport merges the Angular UI's saved servers once.
func TestUI2VPNClientImport(t *testing.T) {
	base := newUI2FakeServer(t, newUI2VPNClientAPI())
	fav, _ := cipher.GenerateKeyPair()
	raw := `{"version":3,"serverList":[{"pk":"` + fav.Hex() + `","countryCode":"de","name":"","customName":"Old fav","flag":"Favorite","inHistory":false,"lastUsed":0}]}`
	vals := url.Values{"servers": {raw}, "get_ip": {"false"}, "units": {"OnlyBits"}}.Encode()
	req := ui2Req(t, http.MethodPost, base+"/vpn/import", "application/x-www-form-urlencoded", vals)
	req.Header.Set("HX-Request", "true")
	resp, err := ui2Client.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	require.Equal(t, "true", resp.Header.Get("HX-Refresh"))

	_, body := ui2Do(t, ui2Req(t, http.MethodGet, base+"/vpn/servers/favorites", "", ""))
	require.Contains(t, body, "Old fav")

	req = ui2Req(t, http.MethodPost, base+"/vpn/import", "application/x-www-form-urlencoded", vals)
	resp, err = ui2Client.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Empty(t, resp.Header.Get("HX-Refresh"), "nothing new, no reload")
}

// TestUI2VPNClientAlias sends the Angular VPN routes to the ui2 pages.
func TestUI2VPNClientAlias(t *testing.T) {
	base := newUI2FakeServer(t, newUI2VPNClientAPI())
	root, pk, _ := strings.Cut(base, "/visors/")
	for path, want := range map[string]string{
		"/vpn/" + pk:                          "../visors/" + pk + "/vpn/status",
		"/vpn/" + pk + "/status":              "../../visors/" + pk + "/vpn/status",
		"/vpn/" + pk + "/servers":             "../../visors/" + pk + "/vpn/servers/public",
		"/vpn/" + pk + "/servers/blocked/1":   "../../../../visors/" + pk + "/vpn/servers/blocked",
		"/vpn/" + pk + "/settings":            "../../visors/" + pk + "/vpn/settings",
		"/visors/" + pk + "/vpn/servers":      "servers/public",
		"/visors/" + pk + "/vpn/servers?q=de": "servers/public",
	} {
		resp, err := ui2Client.Do(ui2Req(t, http.MethodGet, root+path, "", ""))
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusSeeOther, resp.StatusCode, path)
		require.Equal(t, want, resp.Header.Get("Location"), path)
	}
}

// TestUI2VPNClientIP looks up the IP from the hypervisor.
func TestUI2VPNClientIP(t *testing.T) {
	ipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ip_address":"198.51.100.7","country_name":"Germany"}`)) //nolint:errcheck
	}))
	t.Cleanup(ipSrv.Close)
	old := ui2VPNIPURL
	ui2VPNIPURL = ipSrv.URL
	t.Cleanup(func() { ui2VPNIPURL = old })
	base := newUI2FakeServer(t, newUI2VPNClientAPI())
	_, body := ui2HX(t, http.MethodGet, base+"/vpn/ip", "", "")
	require.Contains(t, body, "198.51.100.7")
	require.Contains(t, body, "Germany")
	require.NotContains(t, body, ">warning<")
}

// TestUI2LoginNext returns a login from a VPN client page to that page, as
// the Angular vpnlogin route, and nowhere else.
func TestUI2LoginNext(t *testing.T) {
	srv, pk := newUI2AuthServer(t)
	page := "visors/" + pk.Hex() + "/vpn/status"
	resp, err := ui2Client.Get(srv.URL + "/" + page)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "../../../login?next="+url.QueryEscape(page), resp.Header.Get("Location"))

	_, body := ui2Do(t, ui2Req(t, http.MethodGet, srv.URL+"/login?next="+url.QueryEscape(page), "", ""))
	require.Contains(t, body, `name="next" value="`+page+`"`)
	create := url.Values{"create": {"1"}, "username": {"admin"}, "password": {"Secret123!"}, "confirm": {"Secret123!"}, "next": {page}}
	resp, err = ui2Client.Do(ui2Req(t, http.MethodPost, srv.URL+"/login", "application/x-www-form-urlencoded", create.Encode()))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, page, resp.Header.Get("Location"))

	require.Empty(t, ui2LoginNext("/visors/"+pk.Hex()+"/info"))
	require.Empty(t, ui2LoginNext("//evil.example/visors/"+pk.Hex()+"/vpn/status"))
}
