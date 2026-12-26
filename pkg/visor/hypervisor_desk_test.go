//go:build !mobile

// Package visor pkg/visor/hypervisor_desk_test.go c3-vis-core
package visor

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// deskTestHypervisor builds the minimal Hypervisor uiHandler needs: a visor
// identity, which serveNativeDesk injects as the local PK.
func deskTestHypervisor(t *testing.T) (*Hypervisor, cipher.PubKey) {
	t.Helper()
	pk, _ := cipher.GenerateKeyPair()
	hv := &Hypervisor{
		visor: &Visor{conf: &visorconfig.V1{Common: &visorconfig.Common{PK: pk}}},
	}
	// No module is fetched in a test: the desk is served only from one on disk.
	hv.visor.wasmModuleOnce.Do(func() {})
	return hv, pk
}

// TestNativeDeskServing checks root serving with and without a command module. The old
// Angular address forwards to ui2 and the retired paths and wasm-visor blob stay gone.
func TestNativeDeskServing(t *testing.T) {
	hv, pk := deskTestHypervisor(t)
	_, haveModule := hv.execModule()
	t.Logf("command module available in this build: %v", haveModule)
	h := hv.uiHandler()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	// The same handler as the desk listener carries it: the root is marked.
	hd := deskRootHandler(h)
	getDesk := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		hd.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}

	t.Run("the desk listener's root is the desk with a command module; /angular/ is never the desk", func(t *testing.T) {
		for _, g := range []func(string) *httptest.ResponseRecorder{get, getDesk} {
			if w := g("/angular/"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "route?to=") || strings.Contains(w.Body.String(), "skywireDeskBoot(") {
				t.Errorf("/angular/ must serve the forwarding page and never the desk (status=%d)", w.Code)
			}
		}
		for path, want := range map[string]string{"/index.html": "./", "/angular": "angular/"} {
			if w := get(path); w.Header().Get("Location") != want {
				t.Errorf("%s redirects to %q, want %q", path, w.Header().Get("Location"), want)
			}
		}
		if !haveModule {
			return
		}
		w := getDesk("/")
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Errorf("Content-Type=%q, want text/html", ct)
		}
		body := w.Body.String()
		// The page boots the desk host from the one command module, with the dashboard tab and no
		// help terminal or docs server.
		for _, want := range []string{"wasmURL: '/skywire.wasm'", "autostartVisor: true", "helpTerminal: false", "docsPort: 8002", "hvWindow: true"} {
			if !strings.Contains(body, want) {
				t.Errorf("page lacks %s", want)
			}
		}
		if strings.Contains(body, "wasm-visor.wasm") {
			t.Error("page still names the retired wasm-visor.wasm blob")
		}
		// Relative, since an absolute URL escapes the /vnet/<port>/ prefix (#4499).
		if !strings.Contains(body, "dashboardURL: './?embed=1'") {
			t.Error("page lacks the relative framed-root dashboard window URL")
		}
		if strings.Contains(body, "dashboardURL: '/") {
			t.Error("dashboardURL is absolute — it would escape the vnet prefix")
		}
		// The shell is assembled from the SAME assets the dashboard injection
		// uses plus the shared desk boot.
		for _, want := range []string{`src="/wasm_exec.js"`, `src="/browse.js"`, `src="/desk-boot.js"`, "skywireDeskBoot("} {
			if !strings.Contains(body, want) {
				t.Errorf("page lacks %s", want)
			}
		}
		if !strings.Contains(body, pk.Hex()) {
			t.Error("page lacks the injected local PK")
		}
		// The terminal window is the host's pty page, relative and keyed by the local PK.
		if !strings.Contains(body, "terminalURL: './pty/"+pk.Hex()+"'") {
			t.Error("page lacks the relative pty terminal window URL")
		}
	})

	t.Run("the JS-panel launcher is gone; desk-boot carries the browse-API transport", func(t *testing.T) {
		if w := get("/skywire-browse-launcher.js"); w.Code != http.StatusNotFound {
			t.Errorf("launcher status=%d, want 404 — the engine-free panel was retired", w.Code)
		}
		w := get("/desk-boot.js")
		if w.Code != http.StatusOK {
			t.Fatalf("desk-boot status=%d, want 200", w.Code)
		}
		body := w.Body.String()
		// Without these hooks netscrape uses a /fetch proxy this server lacks, and every foreign
		// URL returns 404.
		for _, want := range []string{"__netscrapeFetch", "/api/browse-stream/", "__netscrapeWebSocket", "/api/browse-ws/"} {
			if !strings.Contains(body, want) {
				t.Errorf("desk-boot lacks %s", want)
			}
		}
	})

	t.Run("the old /desk path redirects to the root", func(t *testing.T) {
		w := get("/desk")
		if w.Code != http.StatusMovedPermanently {
			t.Fatalf("status=%d, want 301", w.Code)
		}
		// Relative on purpose, since "/" under a /vnet/<port>/ prefix reaches another visor.
		if loc := w.Header().Get("Location"); loc != "./" {
			t.Errorf("Location=%q, want ./ (relative, so the vnet prefix survives)", loc)
		}
	})

	t.Run("the retired /dashboard path is gone", func(t *testing.T) {
		for _, p := range []string{"/dashboard", "/dashboard/"} {
			if w := get(p); w.Code != http.StatusNotFound {
				t.Errorf("GET %s → %d, want 404 (the dashboard is the framed root now)", p, w.Code)
			}
		}
	})

	t.Run("desk-boot.js is served beside the page", func(t *testing.T) {
		w := get("/desk-boot.js")
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", w.Code)
		}
		if !strings.Contains(w.Body.String(), "skywireDeskBoot") {
			t.Error("/desk-boot.js does not carry the shared desk boot")
		}
	})

	t.Run("the retired boot path is never exposed on the hypervisor port", func(t *testing.T) {
		// The retired SharedWorker boot files must stay unserved. skywire.wasm is served exactly
		// when there is a command module.
		for _, p := range []string{"/hv-boot.js", "/worker.js"} {
			if w := get(p); w.Code != http.StatusNotFound {
				t.Errorf("GET %s → %d, want 404", p, w.Code)
			}
		}
		want := http.StatusNotFound
		if haveModule {
			want = http.StatusOK
		}
		if w := get("/skywire.wasm"); w.Code != want {
			t.Errorf("GET /skywire.wasm → %d, want %d (module available: %v)", w.Code, want, haveModule)
		}
	})

	t.Run("the legacy wasm-visor blob is gone; Go's loader stays", func(t *testing.T) {
		// Everything that blob carried — netscrape, the desk host, the tab's
		// visor — is a role of the one command module now.
		if w := get("/wasm-visor.wasm"); w.Code != http.StatusNotFound {
			t.Errorf("GET /wasm-visor.wasm → %d, want 404 (the blob was removed)", w.Code)
		}
		w := get("/wasm_exec.js")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /wasm_exec.js → %d, want 200", w.Code)
		}
		if !strings.Contains(w.Body.String(), "globalThis.Go") {
			t.Error("/wasm_exec.js is not Go's loader")
		}
	})
}

// TestDeskShellHTMLWasmMode checks that `hv serve`'s desk on the shared skeleton still
// wires the wasm assets and the harness injection anchor.
func TestDeskShellHTMLWasmMode(t *testing.T) {
	page := string(deskShellHTML(wasmDeskScripts(wasmBrowseOriginScripts(WasmServeConfig{}, "http", "8443", ".mesh.localhost")), deskWasmBootOpts(false, 0, false)))
	for _, want := range []string{
		"wasmURL: '/skywire.wasm'",
		"autostartVisor: true",
		"skywireDeskBoot(",
		// The exact tag ServeWasm's --harness injection keys on.
		`<script src="/desk-boot.js"></script>`,
		// Without the version stamp and poller a desk tab never learns skywire.wasm was rebuilt.
		`window.__SKYWIRE_WASM_VERSION__="` + servedVersionToken + `"`,
		`<script src="/autoupdate.js"></script>`,
		// The real-origin browser needs these, or it stays dormant on every `hv serve` desk.
		`<script src="/browse-responder.js"></script>`,
		`<script src="/browse-transport.js"></script>`,
		`window.__SKYWIRE_BROWSE_ORIGIN__=`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("wasm desk page lacks %s", want)
		}
	}
	if strings.Contains(page, "__DESK_SCRIPTS__") || strings.Contains(page, "__DESK_OPTS__") {
		t.Error("template placeholders leaked into the rendered page")
	}
	// The poller must run before desk-boot, so it is armed even if boot fails.
	if strings.Index(page, "/autoupdate.js") > strings.Index(page, "/desk-boot.js") {
		t.Error("autoupdate.js must be included before desk-boot.js")
	}
	rendered := string(renderServedVersion([]byte(page), "abc-def"))
	if strings.Contains(rendered, servedVersionToken) || !strings.Contains(rendered, `window.__SKYWIRE_WASM_VERSION__="abc-def"`) {
		t.Error("served-version token not filled in the rendered page")
	}
}

// TestServedUIVersionTracksExecWasm checks that /api/ui-version changes with the command
// module and that the desk page boots with that same value.
func TestServedUIVersionTracksExecWasm(t *testing.T) {
	hv, _ := deskTestHypervisor(t)
	h := deskRootHandler(hv.uiHandler())
	get := func(path string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: status=%d", path, w.Code)
		}
		return w.Body.String()
	}
	// /api/ui-version is mounted on the API router, not uiHandler; ask its
	// handler directly.
	version := func() string {
		w := httptest.NewRecorder()
		hv.getUIVersion()(w, httptest.NewRequest(http.MethodGet, "/api/ui-version", nil))
		return w.Body.String()
	}
	v0 := version()
	if v0 == "" {
		t.Fatal("/api/ui-version is empty with the desk assets present")
	}

	// A command module appears (hypervisor.wasm_serve.exec_wasm).
	p := filepath.Join(t.TempDir(), "skywire.wasm")
	if err := os.WriteFile(p, []byte("build one"), 0o600); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 9, 8, 9, 38, 0, 0, time.UTC)
	if err := os.Chtimes(p, t0, t0); err != nil {
		t.Fatal(err)
	}
	hv.c.WasmServe = &visorconfig.WasmServeConf{ExecWasm: p}
	v1 := version()
	if v1 == v0 {
		t.Fatalf("version %q did not change when a command module appeared", v1)
	}
	if !strings.Contains(get("/"), `window.__SKYWIRE_UI_VERSION__="`+v1+`"`) {
		t.Errorf("desk page does not boot with the polled version %q", v1)
	}

	// The module is rebuilt in place while the server runs.
	t1 := t0.Add(5 * time.Hour)
	if err := os.Chtimes(p, t1, t1); err != nil {
		t.Fatal(err)
	}
	if v2 := version(); v2 == v1 {
		t.Fatalf("version %q did not change when the command module was rebuilt", v2)
	}
}

// TestNativeDeskAttachedVisor checks that with a command module the tab boots its own
// visor, attached by WebSocket at /tp/ws, with public autoconnect off.
func TestNativeDeskAttachedVisor(t *testing.T) {
	hv, pk := deskTestHypervisor(t)
	_, haveModule := hv.execModule()
	t.Logf("command module available in this build: %v", haveModule)
	exec := filepath.Join(t.TempDir(), "skywire.wasm")
	if err := os.WriteFile(exec, []byte("\x00asm-test"), 0o600); err != nil {
		t.Fatal(err)
	}
	hv.c.WasmServe = &visorconfig.WasmServeConf{ExecWasm: exec}
	// Through the desk listener's wrapper: the desk page is that root's.
	h := deskRootHandler(hv.uiHandler())
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}

	t.Run("the command module and its worker are served", func(t *testing.T) {
		w := get("/skywire.wasm")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /skywire.wasm → %d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/wasm" {
			t.Errorf("Content-Type=%q, want application/wasm", ct)
		}
		if w.Body.String() != "\x00asm-test" {
			t.Errorf("served body is not the configured module")
		}
		if w := get("/skywire-worker.js"); w.Code != http.StatusOK {
			t.Errorf("GET /skywire-worker.js → %d, want 200", w.Code)
		}
		// The retired SharedWorker boot path stays absent: the attached visor
		// runs in the desk's own terminal, not in a worker the page spawns.
		for _, p := range []string{"/hv-boot.js", "/worker.js"} {
			if w := get(p); w.Code != http.StatusNotFound {
				t.Errorf("GET %s → %d, want 404", p, w.Code)
			}
		}
	})

	t.Run("the page boots a visor attached to this origin", func(t *testing.T) {
		w := get("/")
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", w.Code)
		}
		body := w.Body.String()
		for _, want := range []string{
			"autostartVisor: true",
			// ONE module: the desk host is `skywire desk-host` out of the command
			// module, not a blob of its own.
			"wasmURL: '/skywire.wasm'",
			"execWorkerURL: '/skywire-worker.js'",
			"attach: { pk: '" + pk.Hex() + "', path: '/tp/ws' }",
			// Still the ONE desk: dashboard and pty are the host's.
			"dashboardURL: './?embed=1'",
			"terminalURL: './pty/" + pk.Hex() + "'",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("attached desk page lacks %s", want)
			}
		}
		if strings.Contains(body, "autostartVisor: false") {
			t.Error("attached desk page still carries autostartVisor: false")
		}
	})
}

// TestTransportWSEndpoint checks that /tp/ws refuses without a visor or transport manager.
func TestTransportWSEndpoint(t *testing.T) {
	hv, _ := deskTestHypervisor(t)
	w := httptest.NewRecorder()
	hv.getTransportWS()(w, httptest.NewRequest(http.MethodGet, "/tp/ws", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("no transport manager: status=%d, want 503", w.Code)
	}
	hv.visor = nil
	w = httptest.NewRecorder()
	hv.getTransportWS()(w, httptest.NewRequest(http.MethodGet, "/tp/ws", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("no visor: status=%d, want 503", w.Code)
	}
}

// TestLogUIRootDoesNotTakeEnableMu checks that logUIRoot, which runs under enableMu, does
// not take it again and deadlock (#4484).
func TestLogUIRootDoesNotTakeEnableMu(t *testing.T) {
	hv, _ := deskTestHypervisor(t)
	if hv.logger == nil {
		hv.logger = logging.MustGetLogger("test")
	}
	done := make(chan struct{})
	go func() {
		hv.enableMu.Lock()
		defer hv.enableMu.Unlock()
		hv.logUIRoot()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("logUIRoot blocked while enableMu was held: it takes the mutex again")
	}
}

// TestUIAutoReloaderIsSubpathSafe checks that the reloader uses a relative path and
// ignores a non-OK answer, so it cannot loop under a subpath.
func TestUIAutoReloaderIsSubpathSafe(t *testing.T) {
	if strings.Contains(uiAutoReloadJS, "'/api/ui-version'") {
		t.Fatal("reloader fetches an absolute /api/ui-version: under /vnet/<port>/ that is the outer origin's 404 page")
	}
	if !strings.Contains(uiAutoReloadJS, "'api/ui-version'") || !strings.Contains(uiAutoReloadJS, "r.ok") {
		t.Fatal("reloader must fetch api/ui-version relative to the page and check r.ok")
	}
}

// TestWasmBrowseOriginScripts checks the script load order, which must be responder,
// config, then transport, and the public browse origin of each serving mode.
func TestWasmBrowseOriginScripts(t *testing.T) {
	t.Run("local mode shares the V listener", func(t *testing.T) {
		got := wasmBrowseOriginScripts(WasmServeConfig{}, "http", "8443", ".mesh.localhost")
		for _, want := range []string{
			`suffix:".mesh.localhost"`,
			`scheme:"http"`,
			// B is host-routed on this very listener, so it carries the port.
			`port:"8443"`,
		} {
			if !strings.Contains(got, want) {
				t.Errorf("local browse-origin config lacks %s\ngot: %s", want, got)
			}
		}
	})

	t.Run("hosted mode takes the public scheme and drops the port", func(t *testing.T) {
		got := wasmBrowseOriginScripts(WasmServeConfig{
			BrowseOriginAddr: "127.0.0.1:7998",
			VOrigin:          "https://theskywirenetwork.net",
		}, "http", "7999", ".haltingstate.net")
		// The listener is http behind Caddy, but the browser's origin is https on 443.
		if !strings.Contains(got, `scheme:"https"`) || !strings.Contains(got, `port:""`) {
			t.Errorf("hosted browse-origin config should be https with no port\ngot: %s", got)
		}
		if !strings.Contains(got, `suffix:".haltingstate.net"`) {
			t.Errorf("hosted browse-origin config lacks the configured suffix\ngot: %s", got)
		}
	})

	t.Run("a local desk on a deployed browse domain drops the port", func(t *testing.T) {
		// hv serve --browse-suffix .haltingstate.net with no --browse-origin: the
		// desk is local, its browse origins are the deployment's, on 443.
		got := wasmBrowseOriginScripts(WasmServeConfig{}, "https", "8443", ".haltingstate.net")
		if !strings.Contains(got, `scheme:"https"`) || !strings.Contains(got, `port:""`) {
			t.Errorf("a non-.localhost suffix should be https with no port\ngot: %s", got)
		}
	})

	t.Run("a multi-V deployment takes the scheme of the first origin", func(t *testing.T) {
		got := wasmBrowseOriginScripts(WasmServeConfig{
			BrowseOriginAddr: "127.0.0.1:7998",
			VOrigin:          "https://theskywirenetwork.net,https://linuxontab.magnetosphere.net",
		}, "http", "7999", ".haltingstate.net")
		if !strings.Contains(got, `scheme:"https"`) {
			t.Errorf("comma-separated V origins should still yield a scheme\ngot: %s", got)
		}
	})

	t.Run("configure cannot run before realOrigin exists", func(t *testing.T) {
		got := wasmBrowseOriginScripts(WasmServeConfig{}, "https", "8443", ".mesh.localhost")
		cfgAt := strings.Index(got, "__SKYWIRE_BROWSE_ORIGIN__")
		respAt := strings.Index(got, "browse-responder.js")
		transAt := strings.Index(got, "browse-transport.js")
		if cfgAt < 0 || respAt < 0 || transAt < 0 {
			t.Fatalf("a piece is missing: %s", got)
		}
		if !(cfgAt < respAt && respAt < transAt) {
			t.Errorf("want config < responder < transport, got %d %d %d", cfgAt, respAt, transAt)
		}
	})
}

// TestDeskWasmBootOptsTinyGo checks that a desk served with a TinyGo module
// picks it only for ?wasm=tinygo, and that the options stay valid JavaScript.
func TestDeskWasmBootOptsTinyGo(t *testing.T) {
	if opts := deskWasmBootOpts(false, 0, false); strings.Contains(opts, "tinygo") {
		t.Fatalf("no TinyGo module, but the options mention it:\n%s", opts)
	}
	opts := deskWasmBootOpts(false, 0, true)
	if !strings.Contains(opts, "get('wasm') === 'tinygo' ? '/skywire-tinygo.wasm' : '/skywire.wasm'") {
		t.Fatalf("options do not choose the module by ?wasm=tinygo:\n%s", opts)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	for search, want := range map[string]string{
		"?wasm=tinygo": "/skywire-tinygo.wasm",
		"":             "/skywire.wasm",
		"?wasm=go":     "/skywire.wasm",
	} {
		js := "const location={search:" + strconv.Quote(search) + "};const o=" + opts + ";process.stdout.write(o.wasmURL)"
		out, err := exec.Command(node, "-e", js).Output() //nolint:gosec
		if err != nil {
			t.Fatalf("%q: %v", search, err)
		}
		if string(out) != want {
			t.Errorf("%q: wasmURL %s, want %s", search, out, want)
		}
	}
}
