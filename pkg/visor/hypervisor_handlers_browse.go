//go:build !mobile

// Package visor pkg/visor/hypervisor_handlers_browse.go c3-vis-core
// The native hypervisor's web surfaces, which are the ui2 root, the /angular/ forward and
// the desk listener with its /api/browse* endpoints.
package visor

import (
	"github.com/0magnet/realorigin"

	"context"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/wasmhv"
	"github.com/skycoin/skywire/pkg/wasmhv/browseui"
)

// uiHandler serves the dashboard root, the desk and the browse engine's
// assets. The ui2 pages have routes of their own; anything else here is 404.
func (hv *Hypervisor) uiHandler() http.Handler {
	bootReport := bootReportHandler(hv.logger, "")
	home := hv.ui2Home()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// See wasmhv.ServeVNetFallback: a /vnet/ request here bypassed the worker.
		if strings.HasPrefix(r.URL.Path, "/vnet/") {
			wasmhv.ServeVNetFallback(w, r)
			return
		}
		if r.URL.Path == "/angular" || strings.HasPrefix(r.URL.Path, "/angular/") {
			serveAngularRedirect(w, r)
			return
		}
		switch r.URL.Path {
		// PWA manifest and icons are those of `hv serve`. The service worker is named by the
		// served-build stamp so a new build reinstalls it.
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
			// bottle's vnet service worker, the same asset on every desk origin.
			serveJS(w, browseui.VNetSWJS())
			return
		case "/fsbridge.js":
			// Loaded by a program the desk shell runs in a Worker (bottle proc.js).
			serveJS(w, browseui.FSBridgeJS())
			return
		case "/wasm_exec.js":
			// Go's loader for the one command module below (a std-Go build,
			// so std-Go's wasm_exec.js; the two are a pair).
			serveJS(w, wasmhv.WasmExecJS)
			return
		case "/skywire.wasm":
			// The one skywire command module, kept beside the binary and fetched if absent, or the
			// operator's hypervisor.wasm_serve.exec_wasm.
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
			// The shared desk boot asset that `hv serve` also serves.
			serveJS(w, browseui.DeskBootJS())
			return
		case "/index.html":
			// The old Angular entry point.
			w.Header().Set("Location", "./")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		case "/":
			// The desk is the root only of the desk listener (hypervisor.desk_addr). Other roots and
			// framed requests get ui2, so no desk appears inside a desk window.
			if r.URL.Query().Get("embed") == "1" {
				home.ServeHTTP(w, r)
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
			// The old desk path. Location is relative and set by hand, because http.Redirect would
			// make it "/" and escape a /vnet/<port>/ prefix.
			w.Header().Set("Location", "./")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		http.NotFound(w, r)
	})
}

func serveJS(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b) //nolint:errcheck
}

// browseOriginInjectJS sets __SKYWIRE_BROWSE_ORIGIN__ so browse.js uses the meshproxy
// reverse proxy. It returns "" when BrowseOrigin is off.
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

// serveNativeDesk serves the desk as a shell over the native visor, with autostartVisor,
// help terminal and docs server off. It shares deskShellTemplate with `hv serve`.
func (hv *Hypervisor) serveNativeDesk(w http.ResponseWriter) {
	localPK, browseJS := "", ""
	if hv.visor != nil {
		localPK = hv.visor.conf.PK.Hex()
		browseJS = browseOriginInjectJS(hv.visor)
	}
	// The local PK also tells the desk module that a visor serves this page, so its
	// DirectLoader renders same-origin pages natively.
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

// nativeDeskBootOpts returns the skywireDeskBoot options. URLs are relative so they do not
// escape a /vnet/<port>/ prefix (#4499), and embed=1 drops the top bar.
func nativeDeskBootOpts(localPK string) string {
	opts := "{\n" +
		"  persistDB: 'skywire-desk',\n" +
		"  wasmExecURL: '/wasm_exec.js',\n" +
		"  wasmURL: '/skywire.wasm',\n"
	if localPK != "" {
		// The desk's tab runs its own visor, whose one transport is a WebSocket to /tp/ws here.
		// It does not look for public peers.
		opts += "  autostartVisor: true,\n" +
			"  execWorkerURL: '/skywire-worker.js',\n" +
			"  attach: { pk: '" + localPK + "', path: '/tp/ws' },\n"
	} else {
		opts += "  autostartVisor: false,\n"
	}
	opts +=
		"  helpTerminal: false,\n" +
			// Run the docs in a minimized websh tab. This origin has no docs paths, and an unpaired
			// tab needs them for the pairing procedure.
			"  docsPort: 8002,\n" +
			"  hvWindow: true,\n" +
			"  dashboardURL: './?embed=1',\n"
	if localPK != "" {
		opts += "  terminalURL: './pty/" + localPK + "',\n"
	}
	return opts + "}"
}

// logUIRoot logs once why there is no desk, when the build has no command module.
func (hv *Hypervisor) logUIRoot() {
	// This runs under enableMu, so nothing here may take that mutex again.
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

// servedUIVersion fingerprints the embedded desk client and the command module on disk,
// stat'd per call so the desk reloads after a rebuild.
func (hv *Hypervisor) servedUIVersion() string {
	execPath, _ := hv.execModule()
	return servedVersion(deskAssetsStamp(), execPath)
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

// uiAutoReloadJS reloads when the served fingerprint changes. The path is relative and
// non-OK answers are ignored, or a subpath frame would reload every 30 s.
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

// execModule returns the js/wasm command module served for the desk. A visor that can
// refresh it serves the desk before it has one, since opening it fetches it.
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

// deskRootHandler marks each desk listener request so the root serves the desk. Routes,
// auth and pages are otherwise identical on both listeners.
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

// nativeDeskBrowseScripts loads the desk half of the real-origin browser when browse
// origins are on, so every site opens on an isolated meshproxy origin.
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
