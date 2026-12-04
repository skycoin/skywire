// Package visor pkg/visor/hypervisor_handlers_ui2_vpnclient.go c3-vis-core
package visor

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// The VPN client pages (ui2/vpnclient.templ), the port of the Angular /vpn
// routes. They read the visor summary and the client's connections, and
// change the app through putApp, as vpn-client.service.ts does.

func (hv *Hypervisor) ui2VPNClientRoutes(r *httputil.Router) {
	r.Get("/vpn/{pk}", hv.ui2VPNClientAlias)
	r.Get("/vpn/{pk}/{rest...}", hv.ui2VPNClientAlias)
	r.Get("/visors/{pk}/vpn/status", hv.ui2VPNStatus(false))
	r.Get("/visors/{pk}/vpn/status/live", hv.ui2VPNStatus(true))
	r.Post("/visors/{pk}/vpn/start", hv.ui2VPNConnect(true))
	r.Post("/visors/{pk}/vpn/connect", hv.ui2VPNConnect(false))
	r.Post("/visors/{pk}/vpn/stop", hv.ui2VPNStop())
	r.Get("/visors/{pk}/vpn/servers/{list}", hv.ui2VPNServerList(false))
	r.Get("/visors/{pk}/vpn/servers/{list}/rows", hv.ui2VPNServerList(true))
	r.Get("/visors/{pk}/vpn/servers/options", hv.ui2VPNServerOptions())
	r.Post("/visors/{pk}/vpn/servers/flag", hv.ui2VPNServerChange(ui2VPNServerFlag))
	r.Post("/visors/{pk}/vpn/servers/history-remove", hv.ui2VPNServerChange(ui2VPNServerHistoryRemove))
	r.Post("/visors/{pk}/vpn/servers/edit", hv.ui2VPNServerChange(ui2VPNServerEdit))
	r.Get("/visors/{pk}/vpn/servers/add", func(w http.ResponseWriter, r *http.Request) {
		hv.render(w, r, ui2.VPNServerAdd(r.PathValue("pk"), ""))
	})
	r.Post("/visors/{pk}/vpn/servers/add", hv.ui2VPNServerAdd())
	r.Get("/visors/{pk}/vpn/settings", hv.ui2VPNSettings())
	r.Post("/visors/{pk}/vpn/settings/{setting}", hv.ui2VPNSettingSet())
	r.Post("/visors/{pk}/vpn/import", hv.ui2VPNImport())
	r.Get("/visors/{pk}/vpn/ip", hv.ui2VPNIP)
}

// ui2VPNIPURL answers with the caller's public IP and country.
var ui2VPNIPURL = "https://ip.skycoin.com/"

// ui2VPNIP looks up the current IP from the hypervisor, as getIpData does
// from the browser. ip.skycoin.com sends no CORS header, so a browser
// cannot read it from a hypervisor page.
func (hv *Hypervisor) ui2VPNIP(w http.ResponseWriter, r *http.Request) {
	unknown := hv.ui2T(r, "common.unknown")
	ip, country, failed := unknown, unknown, true
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, ui2VPNIPURL, nil)
	if err == nil {
		c := &http.Client{Timeout: 10 * time.Second}
		if resp, err := c.Do(req); err == nil {
			var body struct {
				IP      string `json:"ip_address"`
				Country string `json:"country_name"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body) == nil && net.ParseIP(body.IP) != nil {
				ip, failed = net.ParseIP(body.IP).String(), false
				if body.Country != "" {
					country = body.Country
				}
			}
			_ = resp.Body.Close() //nolint:errcheck
		}
	}
	hv.render(w, r, ui2.VPNIP(r.PathValue("pk"), ip, country, failed))
}

// ui2VPNClientAlias sends /vpn/<pk>/<page>, the Angular VPN route without
// the #, to the same ui2 page.
func (hv *Hypervisor) ui2VPNClientAlias(w http.ResponseWriter, r *http.Request) {
	var pk cipher.PubKey
	if err := pk.Set(r.PathValue("pk")); err != nil {
		http.NotFound(w, r)
		return
	}
	page := "status"
	switch rest := strings.Trim(r.PathValue("rest"), "/"); {
	case rest == "settings":
		page = "settings"
	case rest == "servers" || strings.HasPrefix(rest, "servers/"):
		page = "servers/public"
		if list, _, _ := strings.Cut(strings.TrimPrefix(rest, "servers/"), "/"); ui2VPNListKnown(list) {
			page = "servers/" + list
		}
	}
	ui2Redirect(w, r, ui2.BaseFor(r.URL.Path)+ui2.VisorURL(pk.Hex(), "vpn/"+page))
}

func ui2VPNListKnown(list string) bool {
	for _, l := range ui2.VPNServerLists {
		if l == list {
			return true
		}
	}
	return false
}

// ui2VPNLoginNextRE is the pages a login may return to, as the Angular
// vpnlogin route returns to the VPN client.
var ui2VPNLoginNextRE = regexp.MustCompile(`^visors/[0-9a-f]{66}/vpn/(status|settings|servers/(public|history|favorites|blocked))$`)

// ui2LoginNext is the page a login returns to: a VPN client page, else none.
func ui2LoginNext(path string) string {
	path = strings.TrimPrefix(path, "/")
	if ui2VPNLoginNextRE.MatchString(path) {
		return path
	}
	return ""
}

// ui2VPNRemote is whether the page is opened from another host, which the
// Angular top bar warns about on the VPN pages.
func ui2VPNRemote(r *http.Request) bool {
	if ui2HypervisorWasm {
		return false
	}
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return !strings.Contains(host, "localhost") && !strings.Contains(host, "127.0.0.1") && host != "::1"
}

// ui2VPNClientLoad reads what the pages show.
func (hv *Hypervisor) ui2VPNClientLoad(ctx *httpCtx, r *http.Request) ui2.VPNClient {
	sum, err := ctx.API.Summary()
	v := ui2.VPNClientOf(r.PathValue("pk"), sum, hv.vpnSavedGet())
	if err == nil && v.Running {
		conns, _ := ctx.API.GetAppConnectionsSummary(ui2.VPNClientApp) //nolint:errcheck // no stats is shown as none
		v.Conn = ui2.VPNConnOf(conns)
	}
	if err != nil {
		v.Err = hv.ui2ErrorText(r, err)
	}
	v.Remote = ui2VPNRemote(r)
	return v
}

func (hv *Hypervisor) ui2VPNStatus(live bool) http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		v := hv.ui2VPNClientLoad(ctx, r)
		if live {
			hv.render(w, r, ui2.VPNStatusLive(v))
			return
		}
		hv.render(w, r, ui2.VPNStatusPage(v))
	})
}

// ui2VPNClientState is the client's selected server and whether it runs.
func ui2VPNClientState(ctx *httpCtx) (srv string, running bool, err error) {
	st, err := ctx.API.App(ui2.VPNClientApp)
	if err != nil || st == nil {
		return "", false, err
	}
	srv, _ = ui2.VPNArgValue(st.Args, "srv")
	return srv, st.Status != appserver.AppStatusStopped && st.Status != appserver.AppStatusErrored, nil
}

// ui2VPNRouteOption reads a hops or mux field, clamped as
// sanitizeRouteOption.
func ui2VPNRouteOption(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 1
	}
	return min(n, ui2.VPNRouteOptionMax)
}

// ui2VPNConnect connects to a server, as processServerChange: it sets the
// server and the route options, restarting a running client or starting a
// stopped one. start is the status page's start button, which keeps the
// selected server and redraws the status. Otherwise the server is srv and
// the page moves to the status.
func (hv *Hypervisor) ui2VPNConnect(start bool) http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		pk := r.PathValue("pk")
		current, running, err := ui2VPNClientState(ctx)
		if err != nil {
			hv.render(w, r, ui2.Toast(hv.ui2ErrorText(r, err), true))
			return
		}
		want := strings.TrimSpace(r.FormValue("srv"))
		if start {
			want = current
		}
		var srv cipher.PubKey
		if err := srv.Set(want); err != nil {
			hv.render(w, r, ui2.Toast(hv.ui2T(r, "vpn.status-page.select-server-warning"), true))
			return
		}
		if s, ok := hv.vpnSavedGet().Find(srv.Hex()); ok && s.Flag == ui2.VPNFlagBlocked {
			hv.render(w, r, ui2.Toast(hv.ui2T(r, "vpn.starting-blocked-server-error"), true))
			return
		}
		hops, mux := ui2VPNRouteOption(r.FormValue("hops")), ui2VPNRouteOption(r.FormValue("mux"))
		env := map[string]string{"VPNMUXROUTES": "0", "VPNMINHOPS": "0"}
		if mux > 1 {
			env["VPNMUXROUTES"] = strconv.Itoa(mux)
		}
		if hops >= 2 {
			env["VPNMINHOPS"] = strconv.Itoa(hops)
		}
		body := map[string]any{"pk": srv, "env": env}
		if !running {
			body["status"] = statusStart
		}
		if err := ui2CallFor(r, pk, ui2.VPNClientApp, hv.putApp(), body); err != nil {
			hv.render(w, r, ui2.Toast(hv.ui2T(r, "vpn.server-change.backend-error")+" "+err.Error(), true))
			return
		}
		_ = hv.vpnSavedChange(func(s *ui2.VPNSaved) { s.HistoryAdd(srv.Hex(), "", time.Now().UnixMilli()) }) //nolint:errcheck // the connection matters more than its history
		if !start {
			w.Header().Set("HX-Redirect", ui2EmbedLocation(r, ui2.BaseFor(r.URL.Path)+ui2.VisorURL(pk, "vpn/status")))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		hv.render(w, r, ui2.VPNStatusLive(hv.ui2VPNClientLoad(ctx, r)))
	})
}

func (hv *Hypervisor) ui2VPNStop() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		cs := []templ.Component{nil}
		if err := ui2CallFor(r, r.PathValue("pk"), ui2.VPNClientApp, hv.putApp(), map[string]any{"status": statusStop}); err != nil {
			cs = append(cs, ui2.Toast(hv.ui2T(r, "vpn.status-page.problem-stopping-error")+" "+err.Error(), true))
		}
		cs[0] = ui2.VPNStatusLive(hv.ui2VPNClientLoad(ctx, r))
		hv.render(w, r, cs...)
	})
}

// ui2ServiceServers lists the public servers of one type the service
// discovery knows, through the /api/services route the Angular pages call.
func (hv *Hypervisor) ui2ServiceServers(r *http.Request, want string, accept []string) ([]ui2.ServerRow, string) {
	if hv.tpvizServer == nil {
		return nil, hv.ui2T(r, "ui2.errors.no-service-discovery")
	}
	// A fresh request: the service list depends on nothing the caller sent.
	r2, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "/api/services?type="+want, nil)
	if err != nil {
		return nil, err.Error()
	}
	cw := &captureWriter{h: http.Header{}, code: http.StatusOK}
	hv.tpvizServer.Handler().ServeHTTP(cw, r2)
	if cw.code != http.StatusOK {
		return nil, cw.errText()
	}
	rows, err := ui2.ServerRowsOf(cw.body.Bytes(), accept)
	if err != nil {
		return nil, hv.ui2T(r, "ui2.errors.bad-service-list", "error", err.Error())
	}
	return rows, ""
}

// ui2VPNServerListLoad reads the list the request asks for.
func (hv *Hypervisor) ui2VPNServerListLoad(ctx *httpCtx, r *http.Request, list string, q ui2.ListQuery) ui2.VPNServerList {
	current, running, err := ui2VPNClientState(ctx)
	var public []ui2.ServerRow
	var errText string
	if list == "public" || !ui2VPNListKnown(list) {
		public, errText = hv.ui2ServiceServers(r, "vpn", []string{"vpn"})
	}
	l := ui2.VPNServerListOf(r.PathValue("pk"), list, public, hv.vpnSavedGet(), current, q)
	l.Running, l.Err = running, errText
	if err != nil && l.Err == "" {
		l.Err = hv.ui2ErrorText(r, err)
	}
	return l
}

func (hv *Hypervisor) ui2VPNServerList(rows bool) http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		l := hv.ui2VPNServerListLoad(ctx, r, r.PathValue("list"), ui2.ParseListQuery(r.FormValue))
		if rows {
			hv.render(w, r, ui2.VPNServerRows(l))
			return
		}
		hv.render(w, r, ui2.VPNServersPage(l, ui2VPNRemote(r)))
	})
}

// ui2VPNServerOptionsOf is the options panel of srv, opened from view.
func (hv *Hypervisor) ui2VPNServerOptionsOf(ctx *httpCtx, r *http.Request, srv, view string) templ.Component {
	s, ok := hv.vpnSavedGet().Find(srv)
	if !ok {
		s = ui2.VPNSavedServer{PK: srv, Flag: ui2.VPNFlagNone}
	}
	current, running, _ := ui2VPNClientState(ctx) //nolint:errcheck // the panel only words its questions by it
	return ui2.VPNServerOptions(r.PathValue("pk"), view, s, strings.EqualFold(current, srv), running)
}

func (hv *Hypervisor) ui2VPNServerOptions() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var srv cipher.PubKey
		if err := srv.Set(r.FormValue("srv")); err != nil {
			hv.render(w, r, ui2.Toast(hv.ui2T(r, "skysocks-tab.select-server.invalid-pk"), true))
			return
		}
		hv.render(w, r, hv.ui2VPNServerOptionsOf(ctx, r, srv.Hex(), r.FormValue("view")))
	})
}

// ui2VPNServerEditFunc changes one saved server from a form and gives the
// toast to show.
type ui2VPNServerEditFunc func(s *ui2.VPNSaved, srv string, r *http.Request) string

func ui2VPNServerFlag(s *ui2.VPNSaved, srv string, r *http.Request) string {
	flag := r.FormValue("flag")
	switch flag {
	case ui2.VPNFlagFavorite:
		s.FlagSet(srv, flag)
		return "vpn.server-options.make-favorite-done"
	case ui2.VPNFlagBlocked:
		s.FlagSet(srv, flag)
		return "vpn.server-options.block-done"
	}
	was, _ := s.Find(srv)
	s.FlagSet(srv, ui2.VPNFlagNone)
	if was.Flag == ui2.VPNFlagBlocked {
		return "vpn.server-options.unblock-done"
	}
	return "vpn.server-options.remove-from-favorites-done"
}

func ui2VPNServerHistoryRemove(s *ui2.VPNSaved, srv string, _ *http.Request) string {
	s.HistoryRemove(srv)
	return "vpn.server-options.remove-from-history-done"
}

func ui2VPNServerEdit(s *ui2.VPNSaved, srv string, r *http.Request) string {
	s.NameSet(srv, r.FormValue("name"))
	s.NoteSet(srv, r.FormValue("note"))
	return "vpn.server-options.edit-value.changes-made-confirmation"
}

// ui2VPNServerChange applies f, then redraws the options panel and, when
// it was opened from a list, the list. Blocking the server the client is
// connected to stops the client, as VpnHelpers.makeBlocked does.
func (hv *Hypervisor) ui2VPNServerChange(f ui2VPNServerEditFunc) http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var srv cipher.PubKey
		if err := srv.Set(r.FormValue("srv")); err != nil {
			hv.render(w, r, ui2.Toast(hv.ui2T(r, "skysocks-tab.select-server.invalid-pk"), true))
			return
		}
		var done string
		if err := hv.vpnSavedChange(func(s *ui2.VPNSaved) { done = f(s, srv.Hex(), r) }); err != nil {
			hv.render(w, r, ui2.Toast(hv.ui2ErrorText(r, err), true))
			return
		}
		if r.FormValue("flag") == ui2.VPNFlagBlocked {
			if current, running, err := ui2VPNClientState(ctx); err == nil && running && strings.EqualFold(current, srv.Hex()) {
				_ = ui2CallFor(r, r.PathValue("pk"), ui2.VPNClientApp, hv.putApp(), map[string]any{"status": statusStop}) //nolint:errcheck // the status page shows the outcome
			}
		}
		view := r.FormValue("view")
		cs := []templ.Component{hv.ui2VPNServerOptionsOf(ctx, r, srv.Hex(), view), ui2.Toast(hv.ui2T(r, done), false)}
		if ui2VPNListKnown(view) {
			l := hv.ui2VPNServerListLoad(ctx, r, view, ui2.ListQuery{})
			l.OOB = true
			cs = append(cs, ui2.VPNServerRows(l))
		}
		hv.render(w, r, cs...)
	})
}

// ui2VPNServerAdd saves a server entered by hand and connects to it, as
// add-vpn-server.component.ts.
func (hv *Hypervisor) ui2VPNServerAdd() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var srv cipher.PubKey
		if err := srv.Set(strings.TrimSpace(r.FormValue("srv"))); err != nil {
			hv.render(w, r, ui2.VPNServerAdd(r.PathValue("pk"), hv.ui2T(r, "skysocks-tab.select-server.invalid-pk")))
			return
		}
		if err := hv.vpnSavedChange(func(s *ui2.VPNSaved) { s.ManualAdd(srv.Hex(), r.FormValue("name"), r.FormValue("note")) }); err != nil {
			hv.render(w, r, ui2.VPNServerAdd(r.PathValue("pk"), err.Error()))
			return
		}
		r.Form.Set("srv", srv.Hex())
		hv.ui2VPNConnect(false).ServeHTTP(w, r)
	})
}

func (hv *Hypervisor) ui2VPNSettings() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		hv.render(w, r, ui2.VPNSettingsPage(hv.ui2VPNClientLoad(ctx, r)))
	})
}

// ui2VPNSettingSet changes one row of the settings page, as
// vpn-settings.component.ts: killswitch and DNS are app settings, minimum
// hops the visor's, IP lookup and data units the saved settings.
func (hv *Hypervisor) ui2VPNSettingSet() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		pk, on := r.PathValue("pk"), r.FormValue("on") == "true"
		var errMsg string
		switch r.PathValue("setting") {
		case "killswitch":
			if err := ui2CallFor(r, pk, ui2.VPNClientApp, hv.putApp(), map[string]any{"killswitch": on}); err != nil {
				errMsg = hv.ui2ErrorText(r, err)
			}
		case "dns":
			dns := strings.TrimSpace(r.FormValue("dns"))
			if dns != "" && net.ParseIP(dns) == nil {
				errMsg = hv.ui2T(r, "apps.vpn-socks-client-settings.dns-error")
			} else if err := ui2CallFor(r, pk, ui2.VPNClientApp, hv.putApp(), map[string]any{"dns": dns}); err != nil {
				errMsg = hv.ui2ErrorText(r, err)
			}
		case "min-hops":
			hops, err := strconv.ParseUint(r.FormValue("hops"), 10, 16)
			if err == nil {
				err = ctx.API.SetMinHops(uint16(hops))
			}
			if err != nil {
				errMsg = hv.ui2ErrorText(r, err)
			}
		case "get-ip":
			errMsg = ui2ErrString(hv.vpnSavedChange(func(s *ui2.VPNSaved) { s.GetIP = &on }))
		case "units":
			u := r.FormValue("units")
			errMsg = ui2ErrString(hv.vpnSavedChange(func(s *ui2.VPNSaved) { s.DataUnits = u }))
		default:
			http.NotFound(w, r)
			return
		}
		v := hv.ui2VPNClientLoad(ctx, r)
		if errMsg != "" {
			hv.render(w, r, ui2.VPNSettings(v, errMsg))
			return
		}
		hv.render(w, r, ui2.VPNSettings(v, ""), ui2.Toast(hv.ui2T(r, "vpn.dns-config.done"), false))
	})
}

func ui2ErrString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ui2VPNImport merges the saved servers and settings the Angular UI kept in
// this browser's localStorage, which ui2.js posts once per change. A page
// that gained anything reloads.
func (hv *Hypervisor) ui2VPNImport() http.HandlerFunc {
	return hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, _ *httpCtx) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			http.Error(w, hv.ui2T(r, "ui2.errors.bad-request"), http.StatusBadRequest)
			return
		}
		var changed bool
		var importErr error
		err := hv.vpnSavedChange(func(s *ui2.VPNSaved) {
			changed, importErr = s.Import(r.PostForm.Get("servers"), r.PostForm.Get("get_ip"), r.PostForm.Get("units"))
		})
		if importErr != nil {
			err = importErr
		}
		if err != nil {
			http.Error(w, hv.ui2T(r, "ui2.errors.bad-request"), http.StatusBadRequest)
			return
		}
		if changed {
			w.Header().Set("HX-Refresh", "true")
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
