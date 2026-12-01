//go:build !mobile

// Package visor pkg/visor/hypervisor_handlers_browse.go c3-vis-core
// The native hypervisor's web surfaces: the Angular dashboard (index.html with
// its version stamp) and the desk on its own listener, whose browser reaches
// the mesh and the clearnet through /api/browse* on this visor.
package visor

import (
	"github.com/0magnet/realorigin"

	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/wasmhv"
	"github.com/skycoin/skywire/pkg/wasmhv/browseui"
)

// postBrowseFetch fetches a dmsg/skynet site for the in-UI browser (local visor).
func (hv *Hypervisor) postBrowseFetch() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req BrowseFetchRequest
		if err := httputil.ReadJSON(r, &req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]string{"error": "bad request"})
			return
		}
		resp, err := hv.visor.BrowseFetch(req)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, resp)
	}
}

// postBrowseClearnet fetches a clearnet URL through a skysocks exit over a route.
func (hv *Hypervisor) postBrowseClearnet() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req BrowseClearnetRequest
		if err := httputil.ReadJSON(r, &req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest, map[string]string{"error": "bad request"})
			return
		}
		resp, err := hv.visor.BrowseClearnet(req)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadGateway, map[string]string{"error": hv.visor.browseErrorText(req, err)})
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, resp)
	}
}

// uiHandler wraps the embedded-UI file server to ALSO serve the browse engine +
// native launcher and to inject them (plus the local visor PK) into index.html,
// so the native hypervisor dashboard gets the same skynet/clearnet browser the
// wasm-visor has.
func (hv *Hypervisor) uiHandler() http.Handler {
	fileServer := uiCacheControl(http.FileServer(http.FS(hv.c.UIAssets)))
	bootReport := bootReportHandler(hv.logger, "")
	home := hv.ui2Home()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// See wasmhv.ServeVNetFallback: a /vnet/ request here bypassed the worker.
		if strings.HasPrefix(r.URL.Path, "/vnet/") {
			wasmhv.ServeVNetFallback(w, r)
			return
		}
		if r.URL.Path == "/angular" || strings.HasPrefix(r.URL.Path, "/angular/") {
			hv.serveAngular(w, r, fileServer)
			return
		}
		switch r.URL.Path {
		// PWA: the desk installs as an app. The manifest and icons are the ones
		// `hv serve` uses; the service worker precaches THIS context's shell and
		// is named by the served-build stamp, so a new build re-installs it.
		case "/manifest.webmanifest":
			w.Header().Set("Content-Type", "application/manifest+json")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(wasmhv.PWAManifest) //nolint:errcheck
			return
		case "/icon-192.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(wasmhv.PWAIcon192) //nolint:errcheck
			return
		case "/icon-512.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(wasmhv.PWAIcon512) //nolint:errcheck
			return
		case "/sw.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(wasmhv.ServiceWorkerFor(hv.servedUIVersion(), []string{"/", "/manifest.webmanifest", "/icon-192.png", "/icon-512.png", "/browse.js", "/desk-boot.js", "/wasm_exec.js", "/skywire-worker.js", "/autoupdate.js"})) //nolint:errcheck
			return
		case "/push-sw.js":
			// Shows the alerts this hypervisor pushes, for a dashboard that
			// has no root service worker of its own.
			serveJS(w, wasmhv.PushSWJS)
			return
		case "/browse.js":
			serveJS(w, browseui.BrowseJS)
			return
		case "/browse-responder.js":
			// The desk's half of the real-origin browser (realorigin): it answers
			// the browse frames meshproxy serves, through browse-transport.js.
			serveJS(w, realorigin.ResponderJS())
			return
		case "/browse-transport.js":
			serveJS(w, wasmhv.BrowseTransportJS)
			return
		case "/vnet-sw.js":
			// bottle's vnet service worker: pages that run in-page servers
			// (a wasm visor in a tab) register it to give their nested
			// browser real /vnet/<port>/ URLs. Same asset on every desk-ish
			// origin, so a page served by the native HV behaves like one
			// served by `hv serve`.
			serveJS(w, browseui.VNetSWJS())
			return
		case "/wasm_exec.js":
			// Go's loader for the one command module below (a std-Go build,
			// so std-Go's wasm_exec.js; the two are a pair).
			serveJS(w, wasmhv.WasmExecJS)
			return
		case "/skywire.wasm":
			// The ONE skywire command module: the desk host, the visor the
			// served desk runs in its terminal, every command. Kept beside
			// the binary and fetched when there is none yet, or the operator's
			// hypervisor.wasm_serve.exec_wasm.
			if p, ok := hv.execModule(); ok {
				hv.wasmModule().ready(r.Context())
				serveExecWasm(w, r, p)
				return
			}
			http.NotFound(w, r)
			return
		case "/skywire-worker.js":
			// The worker every skywire command runs on when the page hosts one.
			serveJS(w, wasmhv.ExecWorkerJS())
			return
		case "/boot-report":
			// The desk page says here when it failed to start (wasmserve_bootreport.go).
			bootReport(w, r)
			return
		case "/desk-boot.js":
			// The shared desk boot (skywireDeskBoot) — same asset `hv serve`
			// exposes, so /desk below boots through the one entry point both
			// serving contexts share.
			serveJS(w, browseui.DeskBootJS())
			return
		case "/index.html":
			// The Angular UI's old entry point.
			w.Header().Set("Location", "angular/")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		case "/":
			// Two roots, one handler. The DESK, with the dashboard as a tab
			// inside it, is the root of the desk listener (hypervisor.desk_addr,
			// :8010). Every other root (the dashboard's own listener
			// hypervisor.addr :8000, the dmsg UI port) is the ui2 visor list. A
			// framed request is never the desk: a desk inside a desk window is
			// never what the embedder wanted.
			//
			// The desk is `skywire desk-host` out of the command module, which
			// is fetched the first time the desk is opened. A visor with no
			// place for one starts no desk listener, and its dashboard is the
			// whole web UI (logUIRoot says so once).
			if r.URL.Query().Get("embed") == "1" {
				// A desk link from before the Angular UI moved; the browser
				// keeps the #/ route across the redirect.
				w.Header().Set("Location", "angular/?"+r.URL.RawQuery)
				w.WriteHeader(http.StatusFound)
				return
			}
			if _, haveExec := hv.execModule(); haveExec && isDeskRoot(r) && fetchDest(r) != "iframe" {
				hv.wasmModule().refresh(r.Context())
				hv.serveNativeDesk(w)
				return
			}
			home.ServeHTTP(w, r)
			return
		case "/desk":
			// The old separate desk path — gone; the desk IS the root now.
			//
			// The Location is written by hand, and is RELATIVE. Reached
			// through the vnet service worker this page lives under a
			// /vnet/<port>/ prefix that the server never sees, so an absolute
			// "/" escapes the prefix and lands on the OUTER server's root — a
			// different visor entirely. "./" is resolved by the BROWSER
			// against the URL it actually asked for, which keeps the prefix.
			// http.Redirect cannot be used here: it resolves a relative
			// target against the request path server-side, turning it back
			// into the absolute "/" this is avoiding.
			w.Header().Set("Location", "./")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

// serveAngular serves the Angular UI under /angular/. Its files come from the
// embedded build. Anything else the bundle asks for relative to its base, such
// as api/, ws or wallet/, is the same path at the root, so it goes back through
// the router there and keeps its auth.
func (hv *Hypervisor) serveAngular(w http.ResponseWriter, r *http.Request, files http.Handler) {
	rest, _ := strings.CutPrefix(r.URL.Path, "/angular")
	rest = strings.TrimPrefix(rest, "/")
	switch {
	case r.URL.Path == "/angular":
		w.Header().Set("Location", "angular/")
		w.WriteHeader(http.StatusMovedPermanently)
		return
	case rest == "" || rest == "index.html":
		hv.serveInjectedIndex(w, r, http.StripPrefix("/angular", files))
		return
	case hv.c.UIAssets != nil && isUIFile(hv.c.UIAssets, rest):
		http.StripPrefix("/angular", files).ServeHTTP(w, r)
		return
	}
	ref, ok := hv.wsMux.Load().(muxRef)
	if !ok {
		http.NotFound(w, r)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + rest
	r2.URL.RawPath = ""
	ref.h.ServeHTTP(w, r2)
}

// isUIFile is whether name is a file, not a directory, in the UI build.
func isUIFile(fsys fs.FS, name string) bool {
	st, err := fs.Stat(fsys, name)
	return err == nil && !st.IsDir()
}

func serveJS(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b) //nolint:errcheck
}

// browseOriginInjectJS returns a JS snippet that sets window.__SKYWIRE_BROWSE_ORIGIN__
// so browse.js loads mesh sites from the native real-origin reverse-proxy
// (meshproxy) instead of the sandboxed-srcdoc transcoder — but ONLY when
// BrowseOrigin (the mesh_proxy module) is enabled. The origin is
// <pk>[.<net>]<suffix>:<port> on the meshproxy's loopback listener; the native
// visor reverse-proxies it over dmsg/skynet server-side (no SW/bridge needed).
// Empty string when disabled → the transcoder fallback stays in effect.
func browseOriginInjectJS(v *Visor) string {
	bo := v.conf.BrowseOrigin
	// Port mode has no per-site subdomains, which isolated browse origins need.
	if bo == nil || !bo.Enable || bo.Mode == "port" {
		return ""
	}
	addr := bo.Addr
	if addr == "" {
		addr = defaultMeshProxyAddr
	}
	port := ""
	if _, p, err := net.SplitHostPort(addr); err == nil {
		port = p
	}
	scheme := "http"
	if bo.TLSCert != "" && bo.TLSKey != "" {
		scheme = "https"
	}
	// The suffix this machine's browser can reach the listener under — see
	// desktopBrowseSuffix; the listener answers it as well as the configured one.
	suffix := desktopBrowseSuffix(bo)
	return `window.__SKYWIRE_BROWSE_ORIGIN__={suffix:` + strconv.Quote(suffix) +
		`,scheme:` + strconv.Quote(scheme) + `,port:` + strconv.Quote(port) + `};`
}

// serveInjectedIndex serves the dashboard's index.html with its build stamp and
// auto-reloader injected before </body>. The desk bundle (browse.js) is not: the
// dashboard has no desk — that lives on the desk listener (serveNativeDesk) —
// and nothing in the Angular bundle reads what browse.js installs. Falls back
// to the plain file server if index.html can't be read.
func (hv *Hypervisor) serveInjectedIndex(w http.ResponseWriter, r *http.Request, fallback http.Handler) {
	if hv.c.UIAssets == nil || hv.visor == nil {
		fallback.ServeHTTP(w, r)
		return
	}
	f, err := hv.c.UIAssets.Open("index.html")
	if err != nil {
		fallback.ServeHTTP(w, r)
		return
	}
	defer f.Close() //nolint:errcheck
	b, err := io.ReadAll(f)
	if err != nil || !bytes.Contains(b, []byte("</body>")) {
		fallback.ServeHTTP(w, r)
		return
	}
	// Stamp the served build's fingerprint + a poller that reloads the tab when
	// a newer build is served (a visor binary with a new embedded UI or desk
	// client, or a rebuilt skywire.wasm), so an open dashboard never sits on a
	// stale build. Mirrors the wasm visor's autoupdate.js.
	ver := hv.servedUIVersion()
	inject := []byte(`<script>window.__SKYWIRE_UI_VERSION__=` + strconv.Quote(ver) + `;</script>` +
		`<script>` + uiAutoReloadJS + `</script>`)
	// A wasm core serving its own dashboard says so, for the copy in hv-tour.js.
	if runtime.GOOS == "js" {
		inject = append(inject, []byte(`<script>window.SKYWIRE_HV_MODE="wasm";</script>`)...)
	}
	out := bytes.Replace(b, []byte("</body>"), append(inject, []byte("</body>")...), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(out) //nolint:errcheck
}

// serveNativeDesk serves THE desk at the root of the desk listener
// (hypervisor.desk_addr) — the same page skeleton and the same desk module `skywire cli hv
// serve` renders (deskShellTemplate in wasmserve.go). There is one desk; what
// differs here is what it is a shell over. desk-boot probes this origin's /ws,
// finds the hypervisor, and bridges the desk's virtual-loopback ports to the
// host visor, so the panels, the nested browser and the terminal all reach the
// native visor and never a visor of the tab's own: autostartVisor is off, the
// help terminal and the docs server (both need the skywire command module,
// which this port does not serve) are off, the dashboard tab is this origin's
// own Angular UI, and the terminal is the host's pty page. The native visor IS
// the visor; the desk is a shell over it.
func (hv *Hypervisor) serveNativeDesk(w http.ResponseWriter) {
	localPK, browseJS := "", ""
	if hv.visor != nil {
		localPK = hv.visor.conf.PK.Hex()
		browseJS = browseOriginInjectJS(hv.visor)
	}
	// Mirror serveInjectedIndex's page environment (local PK, browse-origin
	// mode, served-bundle fingerprint + auto-reloader) so the desk and the
	// dashboard beneath it see the same page and update together. The local
	// PK doubles as the desk module's "this page is served by a visor" signal:
	// its DirectLoader renders same-origin pages natively only when it is set.
	ver := hv.servedUIVersion()
	scripts := `<script>window.__SKYWIRE_LOCAL_PK__=` + strconv.Quote(localPK) +
		`;window.__SKYWIRE_UI_VERSION__=` + strconv.Quote(ver) + `;` + browseJS + `</script>` + "\n" +
		`<script src="/wasm_exec.js"></script>` + "\n" +
		`<script src="/browse.js"></script>` + "\n" +
		nativeDeskBrowseScripts(browseJS) +
		`<script>` + uiAutoReloadJS + `</script>` + "\n" +
		`<script src="/desk-boot.js"></script>`
	page := deskShellHTML(scripts, nativeDeskBootOpts(localPK))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(page) //nolint:errcheck
}

// nativeDeskBootOpts is the skywireDeskBoot options object for the desk the
// native hypervisor serves. The desk host is `skywire desk-host` out of the
// ONE command module (kept beside the binary, or
// hypervisor.wasm_serve.exec_wasm); serveNativeDesk is only reached when
// there is one or it can be fetched. No help terminal and no docs server — each is a whole extra
// Go/wasm runtime the tab never gets back. The dashboard tab is
// this origin's Angular UI — RELATIVE, since through a vnet service worker the
// page can sit under a /vnet/<port>/ prefix the server never sees, and an
// absolute URL would escape onto the outer server (the trap #4499 fixed).
// embed=1 rides in the HASH (the Angular UI is hash-routed) so the framed
// dashboard hides its own taskbar. terminalURL is the host's pty page,
// /pty/<pk>, xterm over a websocket; absent when no visor is attached.
func nativeDeskBootOpts(localPK string) string {
	opts := "{\n" +
		"  persistDB: 'skywire-desk',\n" +
		"  wasmExecURL: '/wasm_exec.js',\n" +
		"  wasmURL: '/skywire.wasm',\n"
	if localPK != "" {
		// The command module is served here, so the desk runs a visor of the
		// tab's own — ATTACHED to this hypervisor: its one transport is a
		// WebSocket back to this origin (see /tp/ws), it does not go looking
		// for public peers, and the host reaches it over that socket.
		opts += "  autostartVisor: true,\n" +
			"  execWorkerURL: '/skywire-worker.js',\n" +
			"  attach: { pk: '" + localPK + "', path: '/tp/ws' },\n"
	} else {
		opts += "  autostartVisor: false,\n"
	}
	opts +=
		"  helpTerminal: false,\n" +
			// The docs, in a minimized websh tab, exactly as the docs site runs
			// them. This was 0 — off — on the reasoning that a native hypervisor
			// serves its own docs; it does not, and never has: every docs path on
			// this origin is a 404. The desk that stands in for the hypervisor UI
			// was the one desk with no documentation in it, which is also why the
			// pairing procedure had nowhere to open from when a tab is unpaired.
			"  docsPort: 8002,\n" +
			"  hvWindow: true,\n" +
			"  dashboardURL: './angular/?embed=1#/?embed=1',\n"
	if localPK != "" {
		opts += "  terminalURL: './pty/" + localPK + "',\n"
	}
	return opts + "}"
}

// logUIRoot says, once at mount, why there is no desk: the build has no
// skywire command module to host one out of, so no desk listener starts and
// the dashboard on HTTPAddr is the whole web UI. Nothing is logged when the
// desk is served.
func (hv *Hypervisor) logUIRoot() {
	// Called from makeMux, which Enable/EnableUI run under enableMu: nothing
	// here may take that mutex again (the native e2e caught a deadlock that
	// way once: /api/ping never answered).
	if hv.logger == nil {
		return
	}
	if _, ok := hv.execModule(); ok {
		return
	}
	hv.logger.Info("no skywire command module beside this binary (make wasm-module, or " +
		"hypervisor.wasm_serve.exec_wasm for a developer override): " +
		"no desk is served; the web UI is the dashboard on " + hv.c.HTTPAddr)
}

// uiVersionHash fingerprints the served UI bundle (short sha256 of index.html,
// which embeds the content-hashed chunk names).
func uiVersionHash(indexHTML []byte) string {
	sum := sha256.Sum256(indexHTML)
	return hex.EncodeToString(sum[:])[:16]
}

// servedUIVersion is the fingerprint the pages on this port boot with and poll
// at /api/ui-version: the Angular bundle (index.html names its content-hashed
// chunks), the desk client this binary embeds, and — when one is served — the
// skywire command module on disk, stat'd per call. That last part is what a
// rebuilt skywire.wasm changes: the desk's own visor is that module, and it
// only ever runs a new one after a reload. Before it was folded in, a desk sat
// on a blob that had been rebuilt several times.
func (hv *Hypervisor) servedUIVersion() string {
	var ui string
	if hv.c.UIAssets != nil {
		if f, err := hv.c.UIAssets.Open("index.html"); err == nil {
			if b, rerr := io.ReadAll(f); rerr == nil {
				ui = uiVersionHash(b)
			}
			_ = f.Close() //nolint:errcheck
		}
	}
	execPath, _ := hv.execModule()
	return servedVersion(ui+"."+deskAssetsStamp(), execPath)
}

// getUIVersion → GET /api/ui-version : the current served-build fingerprint
// (no-store), polled by the injected auto-reloader.
func (hv *Hypervisor) getUIVersion() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(hv.servedUIVersion())) //nolint:errcheck
	}
}

// uiAutoReloadJS polls the served-bundle fingerprint and reloads once it changes
// (a new visor binary shipped a new embedded UI). Silent, with a short grace so
// an in-flight click isn't cut off. The path is RELATIVE and a non-OK answer is
// ignored: the UI is also served under a subpath (the desk's /vnet/<port>/), where
// an absolute /api/ui-version reaches the outer origin's 404 page instead — and
// that text never equals the booted stamp, so the frame reloaded every 30 s.
const uiAutoReloadJS = `(function(){
  var booted = window.__SKYWIRE_UI_VERSION__;
  if (!booted) { return; }
  setInterval(function(){
    fetch('api/ui-version', {cache:'no-store'}).then(function(r){ return r.ok ? r.text() : ''; }).then(function(v){
      if (v && v !== booted) {
        try { console.log('skywire: new hypervisor UI available — reloading'); } catch(e){}
        setTimeout(function(){ location.reload(); }, 1500);
      }
    }).catch(function(){});
  }, 30000);
})();`

// execModule is the skywire command module for js/wasm this hypervisor serves
// for the desk. A visor that can refresh the module serves the desk before it
// has one, since opening the desk is what fetches it.
func (hv *Hypervisor) execModule() (path string, ok bool) {
	explicit := ""
	if hv.c.WasmServe != nil {
		explicit = hv.c.WasmServe.ExecWasm
	}
	path, ok = execModuleSource(explicit)
	if !ok && explicit == "" && path != "" && hv.wasmModule() != nil {
		return path, true
	}
	return path, ok
}

// deskRootKey marks a request that arrived on the desk listener.
type deskRootKey struct{}

// deskRootHandler is the desk listener's handler: the ONE mux, each request
// marked so the root knows to serve the desk. Everything else on the two
// listeners is identical by construction — same routes, same auth, same
// pages — which is what lets the desk's browser open the dashboard by a
// relative URL and land on its own origin.
func deskRootHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deskRootKey{}, true)))
	})
}

// isDeskRoot reports whether r arrived on the desk listener.
func isDeskRoot(r *http.Request) bool {
	v, _ := r.Context().Value(deskRootKey{}).(bool)
	return v
}

// nativeDeskBrowseScripts loads the real-origin browser's desk half when browse
// origins are on (browseJS is their config): with it every site, clearnet
// included, opens on an isolated origin meshproxy serves, as on a wasm desk.
func nativeDeskBrowseScripts(browseJS string) string {
	if browseJS == "" {
		return ""
	}
	return `<script src="/browse-responder.js"></script>` + "\n" +
		`<script src="/browse-transport.js"></script>` + "\n"
}

// wasmModule is the refresher for the module this hypervisor's visor serves.
func (hv *Hypervisor) wasmModule() *wasmModuleRefresher {
	if hv.visor == nil {
		return nil
	}
	return hv.visor.wasmModule()
}
