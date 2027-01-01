// Package visor pkg/visor/hypervisor_handlers_ui2.go c3-vis-core
package visor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// The server rendered UI (pkg/visor/ui2), using the same ctx.API, session and CSRF checks
// as JSON. Every URL is relative so it works under /vnet/<port>/.

// ui2Catalog reads the translation files embedded with ui2.
var ui2Catalog = sync.OnceValue(func() *ui2.Catalog {
	return ui2.NewCatalog(ui2.Translations())
})

// ui2Routes registers the pages. "/" is ui2Home, served by the root handler.
// Static files and the login page are public.
func (hv *Hypervisor) ui2Routes(r *httputil.Router) {
	r.Handle("/static/{file}", ui2Static())
	r.Get("/ui2", ui2Legacy)
	r.HandleFunc("/ui2/{rest...}", ui2Legacy)
	r.Group(func(r *httputil.Router) {
		r.Use(httputil.CompressMin(httputil.CompressMinBytes, 5))
		r.Use(hv.csrfGuard, loginLimit())
		r.Get("/login", hv.ui2LoginPage())
		r.Post("/login", hv.ui2LoginPost())
		r.Post("/logout", hv.ui2Logout())
	})
	r.Group(func(r *httputil.Router) {
		r.Use(hv.ui2Auth, httputil.CompressMin(httputil.CompressMinBytes, 5))
		r.Get("/nodes", hv.ui2Nodes(true))
		r.Get("/nodes/local", hv.ui2LocalVisor)
		r.Get("/nodes/local/{rest...}", hv.ui2LocalVisor)
		r.Get("/visors/{pk}", func(w http.ResponseWriter, r *http.Request) {
			ui2Redirect(w, r, r.PathValue("pk")+"/info")
		})
		hv.ui2NodesRoutes(r)
		hv.ui2BulkRoutes(r)
		hv.ui2HVSettingsRoutes(r)
		hv.ui2ServicesRoutes(r)
		hv.ui2ResourcesRoutes(r)
		hv.ui2FleetUptimeRoutes(r)
		hv.ui2RewardsListRoutes(r)
		hv.ui2NetViewRoutes(r)
		hv.ui2FleetTpsRoutes(r)
		hv.ui2ContactsRoutes(r)
		hv.ui2AppsRoutes(r)
		hv.ui2TransportsRoutes(r)
		hv.ui2RoutingRoutes(r)
		hv.ui2LogsRoutes(r)
		hv.ui2MailRoutes(r)
		hv.ui2ChatRoutes(r)
		hv.ui2TerminalRoutes(r)
		hv.ui2FilesRoutes(r)
		hv.ui2WalletRoutes(r)
		hv.ui2InfoRoutes(r)
		hv.ui2UptimeRoutes(r)
		hv.ui2BandwidthRoutes(r)
		hv.ui2WebProxyRoutes(r)
		hv.ui2SkynetRoutes(r)
		hv.ui2VPNRoutes(r)
		hv.ui2VPNPickRoutes(r)
		hv.ui2VPNClientRoutes(r)
		hv.ui2RewardsRoutes(r)
		hv.ui2DmsgRoutes(r)
		hv.ui2SettingsRoutes(r)
		hv.ui2AlertsRoutes(r)
		hv.ui2MeterRoutes(r)
	})
}

// ui2Static serves the CSS, JS and htmx gzipped. A request naming the file's
// current content hash in ?v= may be cached for good.
func ui2Static() http.Handler {
	files := http.StripPrefix("/static/", http.FileServerFS(ui2.Static()))
	return httputil.CompressMin(httputil.CompressMinBytes, 5)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := ui2.AssetVersion(r.PathValue("file"))
		if v != "" {
			w.Header().Set("ETag", `W/"`+v+`"`)
		}
		if v != "" && r.URL.Query().Get("v") == v {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
}

// ui2Redirect answers 303 with a relative Location, since http.Redirect would drop the
// /vnet/<port>/ prefix. Chrome-less pages stay chrome-less.
func ui2Redirect(w http.ResponseWriter, r *http.Request, loc string) {
	w.Header().Set("Location", ui2EmbedLocation(r, loc))
	w.WriteHeader(http.StatusSeeOther)
}

// ui2HypervisorWasm is whether this hypervisor runs in a browser tab. Its
// pages leave out what needs a host, as the Angular UI's isWasmHvCore does.
var ui2HypervisorWasm = runtime.GOOS == "js"

// ui2EmbedRequested is whether the page asked for the chrome-less view a desk
// window frames (?embed=1). For an htmx request it is the page that sent it.
func ui2EmbedRequested(r *http.Request) bool {
	if r.URL.Query().Get("embed") == "1" {
		return true
	}
	cur, err := url.Parse(r.Header.Get("HX-Current-URL"))
	return err == nil && cur.Query().Get("embed") == "1"
}

// ui2EmbedLocation is loc with embed=1 added when r is chrome-less. Without
// it a framed root is served the desk (framedWithoutEmbed in desk-boot.js).
func ui2EmbedLocation(r *http.Request, loc string) string {
	if !ui2EmbedRequested(r) {
		return loc
	}
	u, err := url.Parse(loc)
	if err != nil || u.Query().Get("embed") == "1" {
		return loc
	}
	q := u.Query()
	q.Set("embed", "1")
	u.RawQuery = q.Encode()
	return u.String()
}

// ui2LocalVisor sends /nodes/local and its tabs to the serving visor's pages, keeping the
// query.
func (hv *Hypervisor) ui2LocalVisor(w http.ResponseWriter, r *http.Request) {
	rest := r.PathValue("rest")
	if rest == "" {
		rest = "info"
	}
	loc := ui2.BaseFor(r.URL.Path) + ui2.VisorURL(hv.c.PK.Hex(), rest)
	if r.URL.RawQuery != "" {
		loc += "?" + r.URL.RawQuery
	}
	ui2Redirect(w, r, loc)
}

// ui2Home is the visor list at the root, behind the session.
func (hv *Hypervisor) ui2Home() http.Handler {
	return hv.ui2Auth(httputil.CompressMin(httputil.CompressMinBytes, 5)(hv.ui2Nodes(false)))
}

// ui2Legacy moves a /ui2/... URL from before ui2 was the root to the same
// path at the root, with a relative Location for the /vnet/<port>/ prefix.
func ui2Legacy(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/ui2"), "/")
	loc := ui2.BaseFor(r.URL.Path) + rest
	if loc == "" {
		loc = "./"
	}
	if r.URL.RawQuery != "" {
		loc += "?" + r.URL.RawQuery
	}
	w.Header().Set("Location", loc)
	w.WriteHeader(http.StatusMovedPermanently)
}

// ui2Auth sends a request without a session to the login page: a page load
// by redirect, an htmx request by HX-Redirect.
func (hv *Hypervisor) ui2Auth(next http.Handler) http.Handler {
	if !hv.c.EnableAuth || hv.users == nil {
		return next
	}
	authed := hv.users.Authorize(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hv.users.SessionLive(r) {
			authed.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("HX-Request") != "" {
			w.Header().Set("HX-Redirect", ui2EmbedLocation(r, "login"))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		loc := ui2.BaseFor(r.URL.Path) + "login"
		if next := ui2LoginNext(r.URL.Path); next != "" {
			loc += "?next=" + url.QueryEscape(next)
		}
		ui2Redirect(w, r, loc)
	})
}

// ui2Ctx is the request context with the page settings the templates read.
func (hv *Hypervisor) ui2Ctx(r *http.Request) context.Context {
	p := ui2.Page{Base: ui2.BaseFor(r.URL.Path), HVPK: hv.c.PK.Hex(), TPViz: hv.tpvizServer != nil,
		Embed: ui2EmbedRequested(r), Wasm: ui2HypervisorWasm, Files: ui2FilesIncluded}
	if hv.visor != nil {
		p.CallPK = p.HVPK
	}
	p.Auth = hv.c.EnableAuth && hv.users != nil && hv.users.SessionLive(r)
	var lang string
	if c, err := r.Cookie(ui2.LangCookie); err == nil {
		lang = c.Value
	}
	p.Lang = ui2.PickLang(lang, r.Header.Get("Accept-Language"))
	p.Zone = ui2.ZoneOf(r)
	var refresh string
	if c, err := r.Cookie(ui2.RefreshCookie); err == nil {
		refresh = c.Value
	}
	p.Refresh = ui2.PickRefresh(refresh)
	return ui2.With(r.Context(), p, ui2Catalog())
}

// render writes the components in order, the first one the page or the
// fragment and any later ones out of band swaps.
func (hv *Hypervisor) render(w http.ResponseWriter, r *http.Request, cs ...templ.Component) {
	hv.renderStatus(w, r, http.StatusOK, cs...)
}

func (hv *Hypervisor) renderStatus(w http.ResponseWriter, r *http.Request, code int, cs ...templ.Component) {
	b, ok := hv.renderBytes(w, r, cs...)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(b) //nolint:errcheck,gosec
}

func (hv *Hypervisor) renderBytes(w http.ResponseWriter, r *http.Request, cs ...templ.Component) ([]byte, bool) {
	ctx := hv.ui2Ctx(r)
	var buf bytes.Buffer
	for _, c := range cs {
		if err := c.Render(ctx, &buf); err != nil {
			httputil.GetLogger(r).WithError(err).Warn("ui2: render")
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return nil, false
		}
	}
	return buf.Bytes(), true
}

// ui2PollHashHeader carries the hash of a polled region's response. The page
// sends back the last one it showed and an unchanged poll gets 204, no swap.
const ui2PollHashHeader = "X-UI2-Hash"

// renderPolled renders like render, but answers 204 when the response is the
// one the page already shows.
func (hv *Hypervisor) renderPolled(w http.ResponseWriter, r *http.Request, cs ...templ.Component) {
	b, ok := hv.renderBytes(w, r, cs...)
	if !ok {
		return
	}
	h := fnv.New64a()
	_, _ = h.Write(b) //nolint:errcheck,gosec // a hash never fails to write
	sum := strconv.FormatUint(h.Sum64(), 36)
	w.Header().Set(ui2PollHashHeader, sum)
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get(ui2PollHashHeader) == sum {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b) //nolint:errcheck,gosec
}

// ui2T translates key for the request's language.
func (hv *Hypervisor) ui2T(r *http.Request, key string, args ...string) string {
	return ui2.T(hv.ui2Ctx(r), key, args...)
}

// ui2ErrorText is err as a page shows it, in the page language when the
// error is one the ui2 handlers make themselves.
func (hv *Hypervisor) ui2ErrorText(r *http.Request, err error) string {
	if err == nil {
		return ""
	}
	for _, e := range ui2ErrorKeys {
		if errors.Is(err, e.err) {
			return hv.ui2T(r, e.key)
		}
	}
	return err.Error()
}

const (
	errUI2UnknownAction    = ui2Err("unknown action")
	errUI2NothingChosen    = ui2Err("nothing chosen")
	errUI2NothingToForward = ui2Err("nothing to forward")
	errUI2NoAppChosen      = ui2Err("no app chosen")
	errUI2PtyFsMountNoDir  = ui2Err("pty fs mount needs a dir")
	errUI2FilesNotServed   = ui2Err("this visor does not serve its files")
	errUI2FilesName        = ui2Err("that is not a name for a file or folder")
	errUI2FilesTaken       = ui2Err("something with that name is already there")
	errUI2FilesAsleep      = ui2Err("the visor is not connected")

	errUI2TransportsUnchecked = ui2Err("the connection was lost and the removal could not be checked")
	errUI2TransportsUndone    = ui2Err("the connection was lost and a transport to remove is still listed")
)

// ui2ErrorKeys are the translation keys of the errors the ui2 handlers make.
var ui2ErrorKeys = []struct {
	err error
	key string
}{
	{errVisorTimeout, "ui2.errors.visor-timeout"},
	{errUI2NoSummary, "ui2.errors.no-summary"},
	{errUI2UnknownAction, "ui2.errors.unknown-action"},
	{errUI2NothingChosen, "ui2.errors.nothing-chosen"},
	{errUI2NothingToForward, "ui2.errors.nothing-to-forward"},
	{errUI2NoAppChosen, "ui2.errors.no-app-chosen"},
	{errUI2PtyFsMountNoDir, "ui2.errors.pty-fs-mount-no-dir"},
	{errUI2FilesNotServed, "files.not-served"},
	{errUI2FilesName, "files.bad-name"},
	{errUI2FilesTaken, "files.taken"},
	{errUI2FilesAsleep, "files.asleep"},
	{errUI2TransportsUnchecked, "ui2.transports.removal-unchecked"},
	{errUI2TransportsUndone, "ui2.transports.removal-undone"},
	{visorapi.ErrPtyFsMountsNotKept, "ui2.errors.pty-fs-mounts-not-kept"},
	{visorapi.ErrPtyFsMountDirTaken, "ui2.errors.pty-fs-mount-dir-taken"},
	{ui2.ErrBadReplyReference, "ui2.errors.bad-reply"},
}

// captureWriter takes a JSON handler's status and body while its headers,
// such as a session cookie, go out on the real response.
type captureWriter struct {
	h    http.Header
	code int
	body bytes.Buffer
}

func (c *captureWriter) Header() http.Header         { return c.h }
func (c *captureWriter) Write(p []byte) (int, error) { return c.body.Write(p) }
func (c *captureWriter) WriteHeader(code int)        { c.code = code }

// errText is the message of a {"error": "..."} body, or the body itself.
func (c *captureWriter) errText() string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(c.body.Bytes(), &e) == nil && e.Error != "" {
		return e.Error
	}
	return http.StatusText(c.code)
}

// innerReq clones r for an in-process handler call. It drops Accept-Encoding
// so a compressing handler hands back a body that can be parsed.
func innerReq(r *http.Request) *http.Request {
	r2 := r.Clone(r.Context())
	r2.Header.Del("Accept-Encoding")
	return r2
}

// callJSON runs a JSON handler with v as the request body.
func callJSON(w http.ResponseWriter, r *http.Request, h http.Handler, v any) *captureWriter {
	b, _ := json.Marshal(v) //nolint:errcheck
	r2 := innerReq(r)
	r2.Body = io.NopCloser(bytes.NewReader(b))
	r2.ContentLength = int64(len(b))
	r2.Header.Set("Content-Type", "application/json")
	cw := &captureWriter{h: w.Header(), code: http.StatusOK}
	h.ServeHTTP(cw, r2)
	w.Header().Del("Content-Type")
	return cw
}

func (hv *Hypervisor) ui2LoginPage() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !hv.c.EnableAuth || hv.users == nil || hv.users.SessionLive(r) {
			ui2Redirect(w, r, "./")
			return
		}
		hv.render(w, r, ui2.LoginPage(!hv.users.AdminExists(), ui2LoginNext(r.URL.Query().Get("next")), ""))
	}
}

// ui2LoginPost logs in through the same handlers as /api/login and
// /api/create-account, from a plain form post.
func (hv *Hypervisor) ui2LoginPost() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !hv.c.EnableAuth || hv.users == nil || hv.users.SessionLive(r) {
			ui2Redirect(w, r, "./")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, err)
			return
		}
		creds := struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}{r.PostForm.Get("username"), r.PostForm.Get("password")}
		create := r.PostForm.Get("create") != "" && !hv.users.AdminExists()
		next := ui2LoginNext(r.PostForm.Get("next"))
		fail := func(msg string) {
			hv.renderStatus(w, r, http.StatusUnauthorized, ui2.LoginPage(create, next, msg))
		}
		if create {
			if creds.Password != r.PostForm.Get("confirm") {
				fail(hv.ui2T(r, "ui2.password-mismatch"))
				return
			}
			if cw := callJSON(w, r, hv.gateCreateAccount(hv.users.CreateAccount()), creds); cw.code != http.StatusOK {
				fail(cw.errText())
				return
			}
		}
		cw := callJSON(w, r, hv.users.Login(), creds)
		switch {
		case cw.code == http.StatusUnauthorized:
			fail(hv.ui2T(r, "login.incorrect-password"))
		case cw.code != http.StatusOK:
			fail(cw.errText())
		case next != "":
			ui2Redirect(w, r, next)
		default:
			ui2Redirect(w, r, "./")
		}
	}
}

func (hv *Hypervisor) ui2Logout() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.c.EnableAuth && hv.users != nil {
			callJSON(w, r, hv.users.Logout(), nil)
		}
		if r.Header.Get("HX-Request") != "" {
			w.Header().Set("HX-Redirect", ui2EmbedLocation(r, "login"))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		ui2Redirect(w, r, "login")
	}
}

// ui2Nodes serves the visor list, or with part only the polled table. A visor with its
// own hypervisor lists that one's visors under its row.
func (hv *Hypervisor) ui2Nodes(part bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The sub-hypervisor walk can take longer than the server's write
		// timeout, as for /api/visors-tree-summary.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(45 * time.Second)) //nolint:errcheck
		ns := ui2NodesOf(hv.visorTree())
		if part {
			hv.render(w, r, ui2.NodeRows(ns, "", true))
			return
		}
		hv.render(w, r, ui2.NodesPage(ns, ""))
	}
}

// ui2NodesOf turns the tree into rows: the local section, each with the
// section of the sub-hypervisor it runs, if any, nested under it.
func ui2NodesOf(secs []VisorTreeSection) []ui2.Node {
	if len(secs) == 0 {
		return nil
	}
	ns := make([]ui2.Node, 0, len(secs[0].Visors))
	direct := map[string]bool{}
	for _, s := range secs[0].Visors {
		n := ui2.NodeOf(s)
		direct[n.PK] = true
		ns = append(ns, n)
	}
	sub := map[string]VisorTreeSection{}
	for _, s := range secs[1:] {
		sub[s.HypervisorPK.Hex()] = s
	}
	for i := range ns {
		s, ok := sub[ns[i].PK]
		if !ok {
			continue
		}
		ns[i].SubErr = s.SubError
		for _, v := range s.Visors {
			c := ui2.NodeOf(v)
			if c.PK == ns[i].PK {
				continue
			}
			c.ViaSub, c.HV = !direct[c.PK], false
			ns[i].Children = append(ns[i].Children, c)
		}
		ui2.SortNodes(ns[i].Children)
	}
	ui2.SortNodes(ns)
	ui2.MarkOutdated(ns)
	return ns
}

// ui2VisorCtx is visorCtx for the pages: a full page load for a visor that
// cannot be reached gets a page saying so instead of a JSON error.
func (hv *Hypervisor) ui2VisorCtx(w http.ResponseWriter, r *http.Request) (*httpCtx, bool) {
	if r.Method != http.MethodGet || r.Header.Get("HX-Request") != "" {
		return hv.visorCtx(w, r)
	}
	cw := &captureWriter{h: w.Header(), code: http.StatusOK}
	ctx, ok := hv.visorCtx(cw, r)
	if ok {
		return ctx, true
	}
	w.Header().Del("Content-Type")
	hv.renderStatus(w, r, cw.code, ui2.VisorError(r.PathValue("pk"), ui2TabSeg(r), cw.errText()))
	return nil, false
}

// ui2TabSeg is the tab segment of a /ui2/visors/{pk}/{tab}/... path.
func ui2TabSeg(r *http.Request) string {
	if t := r.PathValue("tab"); t != "" {
		return t
	}
	if pk := r.PathValue("pk"); pk != "" {
		if _, rest, ok := strings.Cut(r.URL.Path, pk+"/"); ok {
			seg, _, _ := strings.Cut(rest, "/")
			return seg
		}
	}
	return "info"
}
