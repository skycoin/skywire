// Package visor pkg/visor/wasmserve.go c3-vis-core
// ServeWasm serves the standalone wasm-visor PWA, for both `skywire cli hv serve` and the
// visor daemon (--wasm-serve).
package visor

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"html"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0magnet/realorigin"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/ogcard"
	"github.com/skycoin/skywire/pkg/wasmhv"
	"github.com/skycoin/skywire/pkg/wasmhv/ctlbridge"
)

// WasmServeConfig configures ServeWasm. Mirrors the `hv serve` flags.
type WasmServeConfig struct {
	Addr     string // HTTP listen address (e.g. ":8443")
	TLS      bool   // serve HTTPS (self-signed localhost cert, or TLSCert/TLSKey if set)
	TLSCert  string // optional cert file (PEM) — a locally-trusted *.mesh.localhost cert (mkcert) so B-origin iframes load without a per-host accept; empty = built-in self-signed
	TLSKey   string // optional key file (PEM), paired with TLSCert
	Harness  bool   // mount the /ctl/* operator control bridge (DEV ONLY)
	Password string // optional access-password gate
	// BrowseSuffix is the browse-origin domain suffix with leading dot, empty meaning
	// ".mesh.localhost".
	BrowseSuffix string
	// BrowseOriginAddr, when set, also serves the browse-origin SW bootstrap on a second
	// listener, for a hosted deploy behind Caddy. Empty is off.
	BrowseOriginAddr string
	// VOrigin is the public origin of visor app V that B's bootstrap postMessages to, used with
	// BrowseOriginAddr behind a proxy. Empty derives from Addr.
	VOrigin string
	// ExecWasmPath serves the command module from that file at /skywire.wasm. Empty uses the one
	// beside the binary or in the cache (execwasm.DefaultPath).
	ExecWasmPath string
	// ExecWasmTinyGoPath serves a TinyGo build at /skywire-tinygo.wasm for ?wasm=tinygo, using
	// wasmhv.WasmExecTinyGoJS. Empty is none.
	ExecWasmTinyGoPath string
	// module returns the refresher for that module, nil to serve it as it is,
	// as a standalone `hv serve` does.
	module func() *wasmModuleRefresher
	// DeskHelpTerminal opens a second terminal running `skywire --help`. Off by default, as it
	// costs a whole wasm runtime (see deskWasmBootOpts).
	DeskHelpTerminal bool
	// DeskDocsPort runs `skywire doc serve` on this virtual-loopback port.
	// 0 (default) = off, for the same reason.
	DeskDocsPort int
	// BootReportFile keeps the boot reports desks post (wasmserve_bootreport.go)
	// as JSON lines, moved to <file>.1 at 1 MiB. Empty keeps them only in the log.
	BootReportFile string
	// Links are shown under the boot message as plain anchors, so a crawler finds
	// the deployment's other sites before any script runs.
	Links []WasmLink
	// LinuxOnTab is served at /lot/ from a directory or proxied from a site. Setting it makes
	// the desk cross-origin isolated, as LinuxOnTab needs.
	LinuxOnTab string
	// LinuxOnTabOpen opens LinuxOnTab when the desk starts, unless the page
	// link asks for something else. Needs LinuxOnTab.
	LinuxOnTabOpen bool
	Log            *logging.Logger // nil → package default
}

// ServeWasm serves the wasm-visor handler on cfg.Addr until ctx ends. It blocks, and
// returns errors so the caller decides how to react.
func ServeWasm(ctx context.Context, cfg WasmServeConfig) error {
	log := cfg.Log
	if log == nil {
		log = logging.MustGetLogger("wasm-serve")
	}
	// The ONE module everything served here runs out of: the desk host, the
	// tab's visor, every command the terminal executes (execModuleSource).
	execWasmPath, haveExecWasm := execModuleSource(cfg.ExecWasmPath)
	if execWasmPath == "" {
		return errors.New("no place for the skywire command module: pass --exec-wasm")
	}
	if cfg.module == nil && cfg.ExecWasmPath == "" {
		// Standalone, with no visor to fetch it through: the release's.
		standalone := newReleaseModule(execWasmPath, log)
		cfg.module = func() *wasmModuleRefresher { return standalone }
	}
	if !haveExecWasm {
		log.WithField("path", execWasmPath).Info("No skywire command module yet; it is fetched when the desk is first opened")
	}
	cfg.ExecWasmPath = execWasmPath
	// wasmVer fingerprints the build so pages reload on a newer deploy. servedVersion adds the
	// command module's stamp per request, as it is rebuilt in place.
	vh := sha256.New()
	vh.Write([]byte(buildinfo.Version()))
	// Hash the client JS too, so a change to only those assets still bumps the version and ETag.
	vh.Write(wasmhv.DeskBootJS())
	vh.Write(wasmhv.ExecWorkerJS())
	vh.Write(wasmhv.BrowseJS)
	vh.Write(wasmhv.AutoUpdateJS)
	vh.Write(realorigin.ServiceWorkerJS())
	vh.Write(wasmhv.BrowseBootstrapHTML)
	vh.Write(realorigin.ResponderJS())
	vh.Write(wasmhv.BrowseTransportJS)
	wasmVer := hex.EncodeToString(vh.Sum(nil))[:16]
	// etag makes version-bound assets revalidate on every load. max-age caching would serve the
	// old blob after a rebuild-restart.
	etag := `"` + wasmVer + `"`

	// Mesh sites load from an isolated origin B (<pkslug>.mesh.localhost), host-routed on this
	// listener, sharing its TLS cert (RFC §4a/§4b).
	browseScheme := "http"
	if cfg.TLS {
		browseScheme = "https"
	}
	bport := ""
	if _, p, e := net.SplitHostPort(cfg.Addr); e == nil {
		bport = p
	}
	vHostPort := "localhost"
	if bport != "" {
		vHostPort = "localhost:" + bport
	}
	// Browse-origin domain suffix. Empty = local single-listener default.
	suffix := cfg.BrowseSuffix
	if suffix == "" {
		suffix = ".mesh.localhost"
	}
	browseBootstrap := bytes.ReplaceAll(wasmhv.BrowseBootstrapHTML, []byte("__APP_ORIGIN__"), []byte(browseScheme+"://"+vHostPort))
	browseBootstrap = bytes.ReplaceAll(browseBootstrap, []byte("__SUFFIX__"), []byte(suffix))

	// With BrowseOriginAddr set, this process also serves origin B on a second listener behind
	// Caddy. A bind failure is logged, not fatal.
	if cfg.BrowseOriginAddr != "" {
		vOrigin := cfg.VOrigin
		if vOrigin == "" {
			vOrigin = browseScheme + "://" + vHostPort
		}
		go func() {
			if err := ServeBrowseOrigin(ctx, BrowseOriginConfig{
				Addr:     cfg.BrowseOriginAddr,
				VOrigin:  vOrigin,
				Suffix:   suffix,
				TLS:      cfg.TLS,
				TLSCert:  cfg.TLSCert,
				TLSKey:   cfg.TLSKey,
				Log:      log,
				Isolated: cfg.LinuxOnTab != "",
			}); err != nil {
				log.WithError(err).Error("browse-origin bootstrap server failed")
			}
		}()
	}

	mux := http.NewServeMux()
	serveBytes := func(path, ct string, body []byte) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", etag)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = w.Write(body) //nolint:errcheck
		})
	}
	// Go's loader for the one module. It is std-Go's wasm_exec.js because the
	// module is a std-Go build; the loader and the module are a pair.
	serveBytes("/wasm_exec.js", "text/javascript", wasmhv.WasmExecJS)
	// bottle picks this loader instead for a module that imports WASI, as
	// TinyGo builds do.
	if len(wasmhv.WasmExecTinyGoJS) > 0 {
		serveBytes("/wasm_exec_tinygo.js", "text/javascript", wasmhv.WasmExecTinyGoJS)
	}
	serveBytes("/browse.js", "text/javascript", wasmhv.BrowseJS)
	// The vnet service worker gives same-origin /vnet/<port>/ URLs into the page's virtual
	// loopback. It must live beside the pages (scope).
	serveBytes("/vnet-sw.js", "text/javascript", wasmhv.VNetSWJS())
	// Loaded by a program the desk shell runs in a Worker (bottle proc.js).
	serveBytes("/fsbridge.js", "text/javascript", wasmhv.FSBridgeJS())
	// A /vnet/ request that reached the server bypassed the worker (a hard
	// reload, or a first visit); send it back through the worker.
	mux.HandleFunc("/vnet/", wasmhv.ServeVNetFallback)
	// The command worker bundle. The desk probes for it, and runs commands off the drawing
	// thread only if it answers, else in page.
	serveBytes("/skywire-worker.js", "text/javascript", wasmhv.ExecWorkerJS())
	// The full skywire CLI module, which runs the desk host, the tab's visor and every terminal
	// command.
	mux.HandleFunc("/skywire.wasm", func(w http.ResponseWriter, r *http.Request) {
		cfg.refresher().ready(r.Context())
		serveExecWasm(w, r, execWasmPath)
	})
	if cfg.ExecWasmTinyGoPath != "" {
		mux.HandleFunc("/skywire-tinygo.wasm", func(w http.ResponseWriter, r *http.Request) {
			serveExecWasm(w, r, cfg.ExecWasmTinyGoPath)
		})
	}
	// The desk is the one page, at the root. Its terminal runs `skywire autoconfig` to start the
	// full visor, and a stopped visor stays stopped across reloads.
	serveBytes("/desk-boot.js", "text/javascript", wasmhv.DeskBootJS())
	deskPage := withLinks(deskShellHTML(wasmDeskScripts(wasmBrowseOriginScripts(cfg, browseScheme, bport, suffix)), deskWasmBootOpts(cfg.DeskHelpTerminal, cfg.DeskDocsPort, cfg.ExecWasmTinyGoPath != "")), cfg.Links)
	deskPage = withLinkPreview(deskPage)
	if cfg.Harness {
		// --harness injects ctl-bridge.js, which on the desk registers the tab and mirrors the
		// visor's stderr to /ctl/log?tab=<id>.
		deskPage = bytes.Replace(deskPage,
			[]byte(`<script src="/desk-boot.js"></script>`),
			[]byte("<script src=\"/ctl-bridge.js\"></script>\n<script src=\"/desk-boot.js\"></script>"), 1)
	}
	// With LinuxOnTab served, the desk lists it as an app.
	if cfg.LinuxOnTab != "" {
		lotOpen := ""
		if cfg.LinuxOnTabOpen {
			lotOpen = "window.__SKYWIRE_LOT_OPEN__=true;"
		}
		deskPage = bytes.Replace(deskPage,
			[]byte(`<script src="/desk-boot.js"></script>`),
			[]byte("<script>window.__SKYWIRE_LOT_URL__=\"/lot/wasm.html?wisp=vnet:6001\";"+lotOpen+"</script>\n<script src=\"/desk-boot.js\"></script>"), 1)
	}
	// The desk is the root (#4491), so /desk redirects there to keep old links working.
	mux.HandleFunc("/desk", func(w http.ResponseWriter, _ *http.Request) {
		// Write a RELATIVE Location by hand. Behind the /vnet/<port>/ prefix an absolute "/" hits
		// another visor, and http.Redirect would make it absolute.
		w.Header().Set("Location", "./")
		w.WriteHeader(http.StatusMovedPermanently)
	})
	// Where a page whose desk failed to start reports what it saw
	// (wasmserve_bootreport.go).
	mux.HandleFunc("/boot-report", bootReportHandler(log, cfg.BootReportFile))
	serveBytes("/autoupdate.js", "text/javascript", wasmhv.AutoUpdateJS)
	serveBytes("/manifest.webmanifest", "application/manifest+json", wasmhv.PWAManifest)
	serveBytes("/icon-192.png", "image/png", wasmhv.PWAIcon192)
	serveBytes("/icon-512.png", "image/png", wasmhv.PWAIcon512)
	serveBytes(ogcard.SkywirePath, "image/jpeg", ogcard.SkywireJPEG)
	// No COOP/COEP on purpose, since COEP would force it onto cross-origin browse iframes B.
	// The transport pieces come from github.com/0magnet/realorigin.
	serveBytes("/browse-sw.js", "text/javascript", realorigin.ServiceWorkerJS())
	serveBytes("/browse-responder.js", "text/javascript", realorigin.ResponderJS())
	serveBytes("/browse-transport.js", "text/javascript", wasmhv.BrowseTransportJS)
	// The push-only worker browse-transport.js registers per browse frame.
	serveBytes("/push-sw.js", "text/javascript", wasmhv.PushSWJS)
	swJS := wasmhv.ServiceWorkerFor(wasmVer, []string{"./", "manifest.webmanifest", "icon-192.png", "icon-512.png", "wasm_exec.js", "browse.js", "desk-boot.js", "skywire-worker.js", "autoupdate.js"})
	mux.HandleFunc("/sw.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(swJS) //nolint:errcheck
	})
	// /wasm-version is polled by autoupdate.js. It adds the module file's stamp per request, so
	// a tab reloads after skywire.wasm is rebuilt in place.
	mux.HandleFunc("/wasm-version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(servedVersion(wasmVer, cfg.ExecWasmPath))) //nolint:errcheck
	})
	// Distinct browser-tab favicon for the wasm-visor surface (violet mesh-cloud),
	// so it reads apart at a glance from a host-native hypervisor tab.
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(wasmhv.FaviconICO) //nolint:errcheck
	})

	// --harness: the /ctl/* operator control bridge + the ctl-bridge.js the
	// page loads to connect to it. DEV ONLY — unauthenticated control/eval.
	if cfg.Harness {
		ctlbridge.New(log.Printf).Register(mux)
		serveBytes("/ctl-bridge.js", "text/javascript", wasmhv.CtlBridgeJS)
		log.Warn("wasm-serve harness: /ctl/* control bridge mounted (DEV ONLY — do not expose publicly)")
	}

	// Nothing mesh-facing is mounted here, since the visor runs in the tab. Do not add a mesh
	// client, as a throwaway one polluted production discovery (#4500).

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			// The desk is served framed or not, since only embedders of the whole surface frame this
			// root. Opening it brings its module up to date.
			cfg.refresher().refresh(r.Context())
			// The page boots with the fingerprint /wasm-version answers RIGHT
			// NOW, so a poll compares like with like.
			_, _ = w.Write(renderServedVersion(linkPreviewOrigin(deskPage, r), servedVersion(wasmVer, cfg.ExecWasmPath))) //nolint:errcheck
			return
		}
		http.NotFound(w, r)
	})

	if cfg.LinuxOnTab != "" {
		lot, err := lotHandler(cfg.LinuxOnTab)
		if err != nil {
			return err
		}
		mux.Handle("/lot/", lot)
	}
	var handler http.Handler = mux
	if cfg.Password != "" {
		handler = wasmPasswordGate(mux, cfg.Password, cfg.TLS)
		log.Info("wasm-serve access-password gate enabled")
	}
	// Host-route browse origins B: the transport SW goes to the mux, other B requests get the
	// bootstrap shell. The visor origin V is untouched.
	base := handler
	handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isMeshBrowseHost(r.Host, suffix) && r.URL.Path != "/browse-sw.js" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(browseBootstrap) //nolint:errcheck
			return
		}
		base.ServeHTTP(w, r)
	})
	if cfg.LinuxOnTab != "" {
		handler = crossOriginIsolated(handler)
		log.WithField("source", cfg.LinuxOnTab).Info("Serving LinuxOnTab at /lot/, cross-origin isolated")
	}
	srv := &http.Server{
		ErrorLog:          logging.NewStdLogger(log),
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	// Shut the server down when the visor's context is canceled.
	go func() {
		<-ctx.Done()
		_ = srv.Close() //nolint:errcheck
	}()

	if cfg.TLS {
		var cert tls.Certificate
		var err error
		if cfg.TLSCert != "" && cfg.TLSKey != "" {
			// An operator cert (mkcert or wildcard) lets B-origin iframes load without per-host accept.
			cert, err = tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		} else {
			cert, err = wasmLocalhostTLSCert()
		}
		if err != nil {
			return fmt.Errorf("tls cert: %w", err)
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		open := "https://" + browserHostPort(cfg.Addr)
		if cfg.TLSCert != "" {
			log.Infof("serving standalone wasm-visor over HTTPS on %s — open %s", cfg.Addr, open)
		} else {
			log.Infof("serving standalone wasm-visor over HTTPS (self-signed localhost cert) on %s — open %s and accept the cert warning once", cfg.Addr, open)
		}
		if err := srv.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	}
	log.Infof("serving the desk (skywire.wasm: %s) on %s", execWasmPath, cfg.Addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

// BrowseOriginConfig configures ServeBrowseOrigin, which serves only the SW bootstrap for
// origins B (<pk><Suffix>), never content. Front it with Caddy.
type BrowseOriginConfig struct {
	Addr    string          // HTTP listen address (loopback; Caddy fronts it)
	VOrigin string          // the visor app origin V, e.g. "https://theskywirenetwork.net"
	Suffix  string          // browse-origin domain suffix (leading dot), e.g. ".haltingstate.net"
	TLS     bool            // usually false — Caddy terminates TLS
	TLSCert string          // optional PEM cert (paired with TLSKey)
	TLSKey  string          // optional PEM key
	Log     *logging.Logger // nil → package default
	// Isolated sends the cross-origin isolation headers, so an isolated desk
	// (hv serve --lot) can frame these origins. Only that desk should set it.
	Isolated bool
}

// ServeBrowseOrigin serves the SW bootstrap shell for hosts under Suffix and the SW at
// /browse-sw.js, blocking until ctx ends (RFC §4b).
func ServeBrowseOrigin(ctx context.Context, cfg BrowseOriginConfig) error {
	log := cfg.Log
	if log == nil {
		log = logging.MustGetLogger("browse-origin")
	}
	if strings.TrimSpace(cfg.VOrigin) == "" {
		return fmt.Errorf("browse-origin: VOrigin is required")
	}
	suffix := strings.TrimSpace(cfg.Suffix)
	if suffix == "" {
		return fmt.Errorf("browse-origin: Suffix is required")
	}
	if !strings.HasPrefix(suffix, ".") {
		suffix = "." + suffix
	}

	// Worker and routing come from realorigin, but the shell is ours to narrate the slow route
	// build. The worker is /browse-sw.js since /sw.js is the PWA's.
	vOrigins, err := normalizeVOrigins(cfg.VOrigin)
	if err != nil {
		return err
	}
	roCfg := realorigin.Config{
		Suffix:    suffix,
		AppOrigin: vOrigins,
		SWPath:    "/browse-sw.js",
		Shell:     wasmhv.BrowseBootstrapHTML,
	}
	handler, err := realorigin.Handler(roCfg)
	if err != nil {
		return err
	}
	if cfg.Isolated {
		handler = crossOriginIsolated(handler)
	}

	srv := &http.Server{
		ErrorLog:          logging.NewStdLogger(log),
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close() //nolint:errcheck
	}()

	log.Infof("serving browse-origin bootstrap on %s (V-origin %s, suffix %s)", cfg.Addr, cfg.VOrigin, suffix)
	if cfg.TLS {
		var cert tls.Certificate
		var err error
		if cfg.TLSCert != "" && cfg.TLSKey != "" {
			cert, err = tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		} else {
			cert, err = wasmLocalhostTLSCert()
		}
		if err != nil {
			return fmt.Errorf("tls cert: %w", err)
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		if err := srv.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	}
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

// isMeshBrowseHost reports whether a Host header names a browse origin B rather than V. Both
// share one listener on *.mesh.localhost.
func isMeshBrowseHost(h, suffix string) bool {
	host := h
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return strings.HasSuffix(host, suffix)
}

// wasmLocalhostTLSCert returns a self-signed localhost cert for --wasm-serve-tls, cached in
// the temp dir. NOT for production.
func wasmLocalhostTLSCert() (tls.Certificate, error) {
	dir := filepath.Join(os.TempDir(), "skywire-hv-serve-tls")
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")

	if c, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		// Reuse the cached cert only if unexpired and it has the *.mesh.localhost SAN, which browse
		// origins need.
		if leaf, e := x509.ParseCertificate(c.Certificate[0]); e == nil && time.Now().Before(leaf.NotAfter) {
			if slices.Contains(leaf.DNSNames, "*.mesh.localhost") {
				return c, nil
			}
		}
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		// localhost is visor origin V and *.mesh.localhost the browse origins B, so one cert covers
		// them all.
		DNSNames:    []string{"localhost", "mesh.localhost", "*.mesh.localhost"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	if err := os.MkdirAll(dir, 0o700); err == nil {
		_ = os.WriteFile(certPath, certPEM, 0o600) //nolint:errcheck
		_ = os.WriteFile(keyPath, keyPEM, 0o600)   //nolint:errcheck
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}

// wasmPasswordGate gates h by password. The cookie is a random per-process token, not a hash
// of the password, and checks are constant time.
func wasmPasswordGate(h http.Handler, password string, secure bool) http.Handler {
	sessionToken, err := randomHex(32)
	if err != nil {
		// crypto/rand unavailable — fail closed rather than serve unguarded.
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "access gate unavailable", http.StatusServiceUnavailable)
		})
	}
	const cookieName = "skywire-hv-auth"
	loginPage := func(w http.ResponseWriter, msg string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1"><title>skywire</title><body style="background:#0e0c14;color:#cdd2da;font:14px/1.5 system-ui;display:flex;min-height:90vh;align-items:center;justify-content:center"><form method=post action=/__login style="background:#15131c;border:1px solid #2a2342;border-radius:10px;padding:2em;max-width:300px"><h2 style="color:#9d7cff;margin-top:0">skywire</h2><p>%s</p><input name=p type=password placeholder=password autofocus style="width:100%%;box-sizing:border-box;padding:.6em;background:#0e0c14;color:#cdd2da;border:1px solid #2a2342;border-radius:6px"><button style="margin-top:1em;width:100%%;padding:.6em;background:#9d7cff;color:#0e0c14;border:0;border-radius:6px;font-weight:bold;cursor:pointer">enter</button></form></body>`, html.EscapeString(msg)) //nolint:errcheck
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__login" && r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			if r.ParseForm() == nil && subtle.ConstantTimeCompare([]byte(r.FormValue("p")), []byte(password)) == 1 {
				http.SetCookie(w, &http.Cookie{Name: cookieName, Value: sessionToken, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: secure, MaxAge: 7 * 24 * 3600}) //nolint:gosec
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			loginPage(w, "wrong password")
			return
		}
		if c, err := r.Cookie(cookieName); err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(sessionToken)) == 1 {
			h.ServeHTTP(w, r)
			return
		}
		loginPage(w, "access password required")
	})
}

// randomHex returns n cryptographically-random bytes as a lowercase hex string.
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// deskWasmBootOpts renders the skywireDeskBoot options. Help terminal and docs are off,
// since each wasm runtime's memory is never released.
func deskWasmBootOpts(helpTerminal bool, docsPort int, tinyGo bool) string {
	wasmURL := `'/skywire.wasm'`
	if tinyGo {
		wasmURL = `new URLSearchParams(location.search).get('wasm') === 'tinygo' ? '/skywire-tinygo.wasm' : '/skywire.wasm'`
	}
	return fmt.Sprintf(`{
  persistDB: 'skywire-desk',
  wasmURL: %s,
  wasmExecURL: '/wasm_exec.js',
  autostartVisor: true,
  helpTerminal: %t,
  docsPort: %d,
  hvWindow: true,
}`, wasmURL, helpTerminal, docsPort)
}

// wasmDeskScripts lists the desk's scripts. autoupdate.js reloads the tab when
// /wasm-version moves, and the root handler fills the stamp per request.
func wasmDeskScripts(browseOriginJS string) string {
	return `<script src="/wasm_exec.js"></script>` + "\n" +
		`<script src="/browse.js"></script>` + "\n" +
		browseOriginJS +
		`<script>window.__SKYWIRE_WASM_VERSION__="` + servedVersionToken + `";</script>` + "\n" +
		`<script src="/autoupdate.js"></script>` + "\n" +
		`<script src="/desk-boot.js"></script>`
}

// deskShellTemplate is the desk page skeleton shared by `hv serve` and the hypervisor's
// /desk. Context opts are merged over onStatus.
const deskShellTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="manifest" href="manifest.webmanifest">
<meta name="theme-color" content="#0e0c14">
<link rel="apple-touch-icon" href="icon-192.png">
<title>skywire</title>
<style>
  html,body{margin:0;height:100%;background:#0e0c14;color:#cdd2da;font:14px/1.5 system-ui,sans-serif}
  #boot{position:fixed;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:.8em;z-index:10}
  #boot .t{color:#9d7cff;font:600 18px system-ui}
  #boot .s{color:#9aa0a6;font:12px monospace;max-width:44em;text-align:center}
  #boot nav a{color:#9d7cff;margin:0 .6em;font-size:12px;text-decoration:none}
  #boot.gone{display:none}
</style>
</head>
<body>
<div id="boot">
  <div class="t">skywire</div>
  <div class="s" id="boot-msg">loading…</div>
</div>
<script>
// PWA: a service worker keeps the desk shell (and, once fetched, the wasm
// modules) so the installed app opens off the LAN too — its visor then falls
// back to dmsg over wss. The install prompt is offered, not forced.
if ('serviceWorker' in navigator) {
  window.addEventListener('load', function () {
    navigator.serviceWorker.register('sw.js').catch(function (e) { console.warn('sw register failed', e); });
  });
}
// The offer is published for the DESK to surface as an Applications entry
// rather than drawn here as a floating button. A fixed button at the bottom
// right sits exactly where the desk panel is, so it was obscured by the very
// UI it was offered alongside.
//
// State is held rather than only broadcast: beforeinstallprompt fires within a
// second of load, and the desk is a ~170 MB wasm module that takes far longer
// than that to boot, so by the time anything can register a menu entry the
// event is long past. The desk reads available() at boot; the event is only
// for the case where it boots first.
(function () {
  var deferred = null;
  window.__skywireInstall = {
    available: function () { return !!deferred; },
    prompt: function () {
      if (!deferred) { return Promise.resolve(false); }
      var d = deferred;
      d.prompt();
      return d.userChoice.then(function (c) {
        if (c && c.outcome === 'accepted') { deferred = null; }
        return !!(c && c.outcome === 'accepted');
      });
    }
  };
  window.addEventListener('beforeinstallprompt', function (e) {
    e.preventDefault();
    deferred = e;
    window.dispatchEvent(new Event('skywire-install-available'));
  });
  window.addEventListener('appinstalled', function () { deferred = null; });
})();
</script>
<script>
window.__errs = [];
Error.stackTraceLimit = 300;
addEventListener('error', function (e) {
  if (window.__errs.length < 20) {
    var s = String((e.error && e.error.stack) || e.message || e);
    window.__errs.push(s.slice(0, 600) + '\n…\n' + s.slice(-2400));
  }
});
</script>
__DESK_SCRIPTS__
<script>
skywireDeskBoot(Object.assign({
  onStatus: function (s) { var el = document.getElementById('boot-msg'); if (el) el.textContent = s; },
  bootLog: document.getElementById('boot'),
}, __DESK_OPTS__)).then(function () {
  // A boot that keeps a boot log hides the overlay itself.
  if (!skywireDeskBoot.bootLog) document.getElementById('boot').className = 'gone';
}).catch(function (e) {
  var el = document.getElementById('boot-msg');
  if (el) el.textContent = 'boot failed: ' + ((e && e.message) || e);
  if (window.__skywireBootReport) window.__skywireBootReport('failed', {error: String((e && e.message) || e), stack: e && e.stack ? String(e.stack) : ''});
});
</script>
</body>
</html>
`

// deskShellHTML renders the shared desk skeleton for one serving context.
func deskShellHTML(scriptsHTML, deskOptsJS string) []byte {
	out := strings.ReplaceAll(deskShellTemplate, "__DESK_SCRIPTS__", scriptsHTML)
	// The boot reporter goes first, so it sees whatever fails after it.
	out = strings.Replace(out, `<meta charset="utf-8">`, `<meta charset="utf-8">`+"\n<script>"+bootReportJS+"</script>", 1)
	return []byte(strings.ReplaceAll(out, "__DESK_OPTS__", deskOptsJS))
}

// wasmBrowseOriginScripts is the V-side real-origin scripts. Config, responder, transport
// order matters, and only a .localhost suffix uses the V listener.
func wasmBrowseOriginScripts(cfg WasmServeConfig, localScheme, localPort, suffix string) string {
	scheme, port := localScheme, localPort
	if cfg.BrowseOriginAddr != "" || !strings.HasSuffix(strings.ToLower(suffix), ".localhost") {
		scheme, port = "https", ""
		if u, err := url.Parse(strings.TrimSpace(strings.Split(cfg.VOrigin, ",")[0])); err == nil && u.Scheme != "" {
			scheme = u.Scheme
		}
	}
	return `<script>window.__SKYWIRE_BROWSE_ORIGIN__={suffix:` + strconv.Quote(suffix) +
		`,scheme:` + strconv.Quote(scheme) + `,port:` + strconv.Quote(port) + `};</script>` + "\n" +
		`<script src="/browse-responder.js"></script>` + "\n" +
		`<script src="/browse-transport.js"></script>` + "\n"
}

// refresher is the module's refresher, nil when it is served as it is.
func (cfg WasmServeConfig) refresher() *wasmModuleRefresher {
	if cfg.module == nil {
		return nil
	}
	return cfg.module()
}

// WasmLink is a site linked from the served page.
type WasmLink struct{ Name, URL string }

// withLinks adds links under the boot message of a desk page.
func withLinks(page []byte, links []WasmLink) []byte {
	if len(links) == 0 {
		return page
	}
	var b strings.Builder
	b.WriteString(`<nav>`)
	for _, l := range links {
		fmt.Fprintf(&b, `<a href="%s">%s</a>`, html.EscapeString(l.URL), html.EscapeString(l.Name))
	}
	b.WriteString(`</nav>`)
	const msg = `<div class="s" id="boot-msg">loading…</div>`
	return []byte(strings.Replace(string(page), msg, msg+"\n  "+b.String(), 1))
}

// crossOriginIsolated sends the headers that give the page SharedArrayBuffer.
// credentialless and CORP cross-origin keep other frames and resources loading.
func crossOriginIsolated(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Embedder-Policy", "credentialless")
		w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
		h.ServeHTTP(w, r)
	})
}

// browserHostPort is addr as a browser would open it: localhost when the
// server listens on every interface.
func browserHostPort(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}
