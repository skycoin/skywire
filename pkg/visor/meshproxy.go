// Package visor pkg/visor/meshproxy.go c3-vis-core
// Serves mesh sites from real loopback origins (subdomain or port mode), kept off the
// hypervisor UI listener (pkg/wasmhv/browseui/RFC-real-origin-browser.md).
package visor

import (
	"github.com/0magnet/realorigin"

	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxyinterstitial"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynetweb"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/wasmhv"
)

// defaultMeshProxySuffix resolves to loopback with an origin per label. A suffix needs its
// leading dot, or ParseResolverHost leaves a trailing dot and the PK parse fails.
const defaultMeshProxySuffix = ".mesh.localhost"

// defaultMeshProxyAddr is the default listen address. It must stay loopback only because
// mesh content is untrusted.
const defaultMeshProxyAddr = "127.0.0.1:8461"

// meshProxyDefaultPort is the dmsg port dialed when the host names none.
// TODO(realorigin): allow an explicit dmsg port label for non-80 forwards.
const meshProxyDefaultPort = 80

// Port-mode loopback pool defaults (per-site 127.0.0.1:<port> origins).
const (
	defaultMeshPortBase = 8470
	defaultMeshPortSpan = 64
)

type meshCtxKey int

const (
	meshFrameHostKey meshCtxKey = iota
	meshVhostKey
	meshErrKey
	meshNetKey // selected transport: "dmsg" | "skynet" | "" (auto)
)

// meshResolveFn maps an inbound Host to the destination PK, port, upstream vhost and
// network ("dmsg", "skynet" or "" for auto).
type meshResolveFn func(inHost string) (dest cipher.PubKey, port uint16, vhost, network string, err error)

// meshTransport picks dmsg or skynet from the request context. Auto tries skynet first and
// falls back to dmsg, and a nil skynet means dmsg only.
type meshTransport struct {
	dmsg   http.RoundTripper
	skynet http.RoundTripper
}

func (t *meshTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	network, _ := req.Context().Value(meshNetKey).(string)
	switch network {
	case "dmsg":
		return t.dmsg.RoundTrip(req)
	case "skynet":
		if t.skynet == nil {
			return nil, fmt.Errorf("skynet transport unavailable (router not ready)")
		}
		return t.skynet.RoundTrip(req)
	default: // auto: skynet first, dmsg fallback
		if t.skynet != nil {
			if resp, err := t.skynet.RoundTrip(req); err == nil {
				return resp, nil
			}
			// rewind the body (if replayable) before the dmsg attempt
			if req.GetBody != nil {
				if b, e := req.GetBody(); e == nil {
					req.Body = b
				}
			}
		}
		return t.dmsg.RoundTrip(req)
	}
}

// skynetHTTPTransport streams HTTP over a skywire route after the skynet port handshake.
// The outbound URL host is "<hexpk>:<port>".
func (v *Visor) skynetHTTPTransport() http.RoundTripper {
	return &http.Transport{
		DisableCompression: true,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if v.router == nil {
				return nil, fmt.Errorf("skynet: router not ready")
			}
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			var pk cipher.PubKey
			if err := pk.Set(host); err != nil {
				return nil, fmt.Errorf("skynet: bad dest %q: %w", host, err)
			}
			port, err := strconv.ParseUint(portStr, 10, 16)
			if err != nil {
				return nil, fmt.Errorf("skynet: bad port %q: %w", portStr, err)
			}
			conn, err := v.router.DialRoutes(ctx, pk, 0, routing.Port(skyenv.SkyForwardingServerPort), nil)
			if err != nil {
				return nil, fmt.Errorf("skynet dial: %w", err)
			}
			if err := skynetweb.PerformHandshake(conn, uint16(port)); err != nil {
				_ = conn.Close() //nolint:errcheck
				return nil, fmt.Errorf("skynet handshake: %w", err)
			}
			return conn, nil
		},
	}
}

// meshRoundTripper builds the dmsg and skynet dispatcher. The caller must have checked that
// v.dmsgHTTP.Transport is non-nil.
func (v *Visor) meshRoundTripper() *meshTransport {
	// DialContext checks v.router at dial time, so a router that comes up later still works.
	return &meshTransport{dmsg: v.dmsgURLTransport(), skynet: v.skynetHTTPTransport()}
}

// meshInterstitialSoftTimeout is how long a cold navigation waits for content before the
// interstitial. It is above a warm dial and well under a cold route (about 13 s).
const meshInterstitialSoftTimeout = 4 * time.Second

// meshInterstitialRT serves an interstitial for cold routes while a detached round-trip, one
// per destination, warms them. Warm destinations block for the real response.
type meshInterstitialRT struct {
	next http.RoundTripper
	soft time.Duration
	// streamMax bounds how long the streaming interstitial waits before offering a manual retry.
	// The background round-trip keeps running.
	streamMax time.Duration

	mu       sync.Mutex
	warm     map[string]struct{} // destinations with a confirmed round-trip
	inFlight map[string]struct{} // destinations with a warm-up dial in progress
}

// meshStreamMax is the default streaming-interstitial hold time (a touch above a
// cold multi-hop route's worst case, so the "route up → reload" lands live).
const meshStreamMax = 25 * time.Second

func newMeshInterstitialRT(next http.RoundTripper, soft time.Duration) *meshInterstitialRT {
	return &meshInterstitialRT{
		next:      next,
		soft:      soft,
		streamMax: meshStreamMax,
		warm:      map[string]struct{}{},
		inFlight:  map[string]struct{}{},
	}
}

// meshDestKey keys the warm and in-flight registries. The net label keeps the dmsg and
// skynet variants of one PK apart.
func meshDestKey(req *http.Request) string {
	network, _ := req.Context().Value(meshNetKey).(string)
	return network + "|" + req.URL.Host
}

// interstitialEligible allows only top-level document GETs, since HTML in place of a
// subresource or POST would corrupt the page or drop a body.
func interstitialEligible(req *http.Request) bool {
	if req.Method != http.MethodGet {
		return false
	}
	if dest := req.Header.Get("Sec-Fetch-Dest"); dest != "" {
		return dest == "document"
	}
	return strings.Contains(strings.ToLower(req.Header.Get("Accept")), "text/html")
}

func (rt *meshInterstitialRT) isWarm(key string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	_, ok := rt.warm[key]
	return ok
}

func (rt *meshInterstitialRT) markWarm(key string) {
	rt.mu.Lock()
	rt.warm[key] = struct{}{}
	rt.mu.Unlock()
}

// coolDown forgets a warm destination after a failure, so the interstitial can show again.
func (rt *meshInterstitialRT) coolDown(key string) {
	rt.mu.Lock()
	delete(rt.warm, key)
	rt.mu.Unlock()
}

// acquireWarmup marks key as warming and reports whether this caller won the right to dial.
func (rt *meshInterstitialRT) acquireWarmup(key string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, busy := rt.inFlight[key]; busy {
		return false
	}
	rt.inFlight[key] = struct{}{}
	return true
}

func (rt *meshInterstitialRT) releaseWarmup(key string) {
	rt.mu.Lock()
	delete(rt.inFlight, key)
	rt.mu.Unlock()
}

type meshRTResult struct {
	resp *http.Response
	err  error
}

// RoundTrip implements http.RoundTripper.
func (rt *meshInterstitialRT) RoundTrip(req *http.Request) (*http.Response, error) {
	// A resolve failure stashed by Rewrite is a hard error (bad host / no suffix);
	// render the branded error page rather than dialing "invalid.mesh".
	if me, _ := req.Context().Value(meshErrKey).(string); me != "" {
		return rt.interstitialResponse(req, me, true), nil
	}

	key := meshDestKey(req)

	// Warm destination, or a request that can't carry an HTML page: block for the
	// real response (any delay here is a slow origin, not route warm-up).
	if !interstitialEligible(req) || rt.isWarm(key) {
		resp, err := rt.next.RoundTrip(req)
		switch {
		case err == nil:
			rt.markWarm(key)
		case rt.isWarm(key):
			rt.coolDown(key)
		}
		return resp, err
	}

	// Cold + eligible. Only one warm-up dial per destination: concurrent cold
	// requests (or rapid refreshes) get the interstitial without piling up dials.
	if !rt.acquireWarmup(key) {
		return rt.interstitialResponse(req, "", false), nil
	}

	// Detached from request cancel so the route keeps warming for the next refresh.
	detached := req.WithContext(context.WithoutCancel(req.Context()))
	ch := make(chan meshRTResult, 1)
	go func() {
		resp, err := rt.next.RoundTrip(detached)
		ch <- meshRTResult{resp: resp, err: err}
	}()

	timer := time.NewTimer(rt.soft)
	defer timer.Stop()
	select {
	case res := <-ch:
		rt.releaseWarmup(key)
		if res.err != nil {
			// Failed before the soft deadline: auto-refresh for a transient
			// warm-up signal, hard error otherwise.
			return rt.interstitialResponse(req, res.err.Error(), !proxyinterstitial.IsTransient(res.err)), nil
		}
		rt.markWarm(key)
		return res.resp, nil
	case <-timer.C:
		// Stream live progress from the same round-trip and reload into content when it lands.
		return rt.streamingInterstitialResponse(req, ch, key), nil
	}
}

// streamingInterstitialResponse streams route setup progress from the round-trip on ch,
// ending in a reload or the error and a retry button.
func (rt *meshInterstitialRT) streamingInterstitialResponse(req *http.Request, ch <-chan meshRTResult, key string) *http.Response {
	target := meshInterstitialTarget(req)
	mech := meshInterstitialMechanism(target)
	label := mech
	if label == "" {
		label = "skywire"
	}
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()                                                                                      //nolint:errcheck
		_, _ = io.WriteString(pw, proxyinterstitial.StreamOpen(target, mech))                                 //nolint:errcheck
		_, _ = io.WriteString(pw, proxyinterstitial.StreamStep("Building a route over "+label+"…", "active")) //nolint:errcheck
		timer := time.NewTimer(rt.streamMax)
		defer timer.Stop()
		select {
		case res := <-ch:
			rt.releaseWarmup(key)
			if res.err == nil {
				rt.markWarm(key)
				drainAndClose(res.resp)
				_, _ = io.WriteString(pw, proxyinterstitial.StreamStep("Route group up", "done")) //nolint:errcheck
				_, _ = io.WriteString(pw, proxyinterstitial.StreamClose(true, ""))                //nolint:errcheck
				return
			}
			_, _ = io.WriteString(pw, proxyinterstitial.StreamStep(proxyinterstitial.StatusLine(res.err), "err")) //nolint:errcheck
			_, _ = io.WriteString(pw, proxyinterstitial.StreamClose(false, res.err.Error()))                      //nolint:errcheck
		case <-timer.C:
			// Stop streaming but let the detached round-trip finish + recycle.
			go func() {
				res := <-ch
				rt.releaseWarmup(key)
				if res.err == nil {
					rt.markWarm(key)
					drainAndClose(res.resp)
				}
			}()
			_, _ = io.WriteString(pw, proxyinterstitial.StreamStep("route still warming — try again", "err")) //nolint:errcheck
			_, _ = io.WriteString(pw, proxyinterstitial.StreamClose(false, "route still warming"))            //nolint:errcheck
		}
	}()
	h := make(http.Header)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store, must-revalidate")
	// The page's retry script reads this header to tell another interstitial from real content.
	h.Set(proxyinterstitial.MarkerHeader, "1")
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     h,
		Body:       pr,
		Request:    req,
	}
}

// interstitialResponse builds a synthetic response with the interstitial, which
// ModifyResponse passes through since it only rewrites 3xx.
func (rt *meshInterstitialRT) interstitialResponse(req *http.Request, detail string, failed bool) *http.Response {
	target := meshInterstitialTarget(req)
	body := proxyinterstitial.Page(target, detail, meshInterstitialMechanism(target), failed)
	status := http.StatusOK
	if failed {
		status = http.StatusBadGateway
	}
	h := make(http.Header)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store, must-revalidate")
	h.Set(proxyinterstitial.MarkerHeader, "1")
	return &http.Response{
		StatusCode:    status,
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        h,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}

// meshInterstitialMechanism returns the forwarding label for the target, skynet for .skynet
// and dmsg for .dmsg, else empty (shown as "skywire").
func meshInterstitialMechanism(target string) string {
	switch {
	case strings.Contains(target, "skynet"):
		return "skynet"
	case strings.Contains(target, "dmsg"):
		return "dmsg"
	default:
		return ""
	}
}

func meshInterstitialTarget(req *http.Request) string {
	ctx := req.Context()
	if vhost, _ := ctx.Value(meshVhostKey).(string); vhost != "" {
		return vhost
	}
	frameHost, _ := ctx.Value(meshFrameHostKey).(string)
	return frameHost
}

// drainAndClose returns a warmed dmsg stream to the idle pool, which needs a full drain.
func drainAndClose(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body) //nolint:errcheck
	_ = resp.Body.Close()                 //nolint:errcheck
}

// peelNetLabel strips an optional dmsg or skynet label from the end of core, the host
// without its suffix. "" means auto.
func peelNetLabel(core string) (rest, network string) {
	for _, n := range []string{"skynet", "dmsg"} {
		if before, ok := strings.CutSuffix(core, "."+n); ok {
			return before, n
		}
	}
	return core, ""
}

// newMeshReverseProxy builds the proxy that forwards browse requests to the destination
// resolve picks and streams the response back.
func (v *Visor) newMeshReverseProxy(resolve meshResolveFn) (*httputil.ReverseProxy, error) {
	if v.dmsgHTTP == nil || v.dmsgHTTP.Transport == nil {
		return nil, fmt.Errorf("dmsg HTTP client not ready")
	}
	return &httputil.ReverseProxy{
		// The dispatcher is wrapped with the cold route interstitial.
		Transport: newMeshInterstitialRT(v.meshRoundTripper(), meshInterstitialSoftTimeout),
		// Flush at once so progress fragments and streaming sites reach the browser.
		FlushInterval: -1,
		// Rewrite, unlike Director, adds no X-Forwarded-* headers, for privacy.
		Rewrite: func(pr *httputil.ProxyRequest) {
			dest, port, vhost, network, err := resolve(hostWithoutPort(pr.In.Host))
			ctx := pr.In.Context()
			if err != nil {
				pr.Out.URL.Scheme = "http"
				pr.Out.URL.Host = "invalid.mesh"
				pr.Out = pr.Out.WithContext(context.WithValue(ctx, meshErrKey, err.Error()))
				return
			}
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = fmt.Sprintf("%s:%d", dest.Hex(), port)
			// Upstream sees the real vhost (name-based backends like caddy need it).
			if vhost != "" {
				pr.Out.Host = vhost
			} else {
				pr.Out.Host = dest.Hex()
			}
			ctx = context.WithValue(ctx, meshFrameHostKey, pr.In.Host)
			ctx = context.WithValue(ctx, meshVhostKey, vhost)
			ctx = context.WithValue(ctx, meshNetKey, network)
			pr.Out = pr.Out.WithContext(ctx)
		},
		ModifyResponse: func(resp *http.Response) error {
			ctx := resp.Request.Context()
			frameHost, _ := ctx.Value(meshFrameHostKey).(string)
			vhost, _ := ctx.Value(meshVhostKey).(string)
			rewriteMeshLocation(resp, frameHost, vhost)
			return nil // headers pass through verbatim (the whole point vs. the old bridge)
		},
		// Navigations get the branded page. Subresources get a plain status so no HTML is injected.
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			detail := err.Error()
			failed := true
			if me, _ := r.Context().Value(meshErrKey).(string); me != "" {
				detail = me
			} else {
				failed = !proxyinterstitial.IsTransient(err)
			}
			if !interstitialEligible(r) {
				http.Error(w, "mesh proxy: "+detail, http.StatusBadGateway)
				return
			}
			status := http.StatusOK
			if failed {
				status = http.StatusBadGateway
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store, must-revalidate")
			w.Header().Set(proxyinterstitial.MarkerHeader, "1")
			w.WriteHeader(status)
			// proxyinterstitial.Page HTML-escapes target and detail, so the rendered
			// document carries no unescaped request-derived content (no XSS).
			mt := meshInterstitialTarget(r)
			_, _ = io.WriteString(w, proxyinterstitial.Page(mt, detail, meshInterstitialMechanism(mt), failed)) //nolint:errcheck,gosec // G705: Page escapes all interpolated values
		},
	}, nil
}

// subdomainResolver parses <vhost>.<base32pk>[.<net>]<suffix>. aliases maps bare names to
// PKs, as in the dmsgweb resolver.
func subdomainResolver(suffix string, names skynetweb.ResolverNames) meshResolveFn {
	return func(inHost string) (cipher.PubKey, uint16, string, string, error) {
		if !strings.HasSuffix(inHost, suffix) {
			return cipher.PubKey{}, 0, "", "", fmt.Errorf("host %q has no suffix %q", inHost, suffix)
		}
		core, network := peelNetLabel(strings.TrimSuffix(inHost, suffix))
		h, err := names.Parse(core+suffix, suffix)
		return h.Dest, h.WebPort(meshProxyDefaultPort), h.Vhost, network, err
	}
}

// rewriteMeshLocation makes redirects to the upstream vhost relative so the browser stays on
// this origin. Other hosts are left alone.
func rewriteMeshLocation(resp *http.Response, frameHost, vhost string) {
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return
	}
	loc := resp.Header.Get("Location")
	if loc == "" || frameHost == "" {
		return
	}
	u, err := url.Parse(loc)
	if err != nil {
		return
	}
	if u.Host == "" || strings.EqualFold(u.Host, vhost) {
		np := u.Path
		if np == "" {
			np = "/"
		}
		if u.RawQuery != "" {
			np += "?" + u.RawQuery
		}
		resp.Header.Set("Location", np) // relative → browser resolves against the frame origin
	}
}

func hostWithoutPort(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
}

// normalizeMeshSuffix returns the suffix with a guaranteed leading dot, defaulting
// to .mesh.localhost when empty.
func normalizeMeshSuffix(s string) string {
	if s == "" {
		return defaultMeshProxySuffix
	}
	if !strings.HasPrefix(s, ".") {
		return "." + s
	}
	return s
}

// serveMeshHTTP listens on addr and serves h until ctx is done, over HTTPS when
// both certFile and keyFile are set, otherwise plain HTTP.
func serveMeshHTTP(ctx context.Context, addr string, h http.Handler, certFile, keyFile string, log logging.FieldLogger) error {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("mesh proxy listen %s: %w", addr, err)
	}
	srv := &http.Server{Handler: h, ErrorLog: logging.NewStdLogger(log)} //nolint:gosec // local loopback reverse proxy
	go func() {
		<-ctx.Done()
		_ = srv.Close() //nolint:errcheck
	}()
	if certFile != "" && keyFile != "" {
		err = srv.ServeTLS(lis, certFile, keyFile)
	} else {
		err = srv.Serve(lis)
	}
	if err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// initMeshProxy starts the browse proxy if BrowseOrigin is enabled. ServeMeshProxy blocks,
// so it runs in a goroutine, and this module must depend on dmsg.
func initMeshProxy(ctx context.Context, v *Visor, log *logging.Logger) error {
	bo := v.conf.BrowseOrigin
	if bo == nil || !bo.Enable {
		return nil
	}
	mode := bo.Mode
	if mode == "" {
		mode = "subdomain"
	}
	log.WithField("mode", mode).WithField("addr", bo.Addr).
		WithField("suffix", bo.Suffix).WithField("tls", bo.TLSCert != "" && bo.TLSKey != "").
		Info("starting real-origin browse proxy")
	go func() {
		if err := v.ServeMeshProxy(ctx, bo, v.browseAliases()); err != nil {
			log.WithError(err).Warn("real-origin browse proxy stopped")
		}
	}()
	return nil
}

// ServeMeshProxy runs the browse origin listeners until ctx is done, in subdomain (default)
// or port mode. aliases maps friendly labels to PKs.
func (v *Visor) ServeMeshProxy(ctx context.Context, cfg *visorconfig.BrowseOriginConfig, aliases map[string]cipher.PubKey) error {
	addr := cfg.Addr
	if addr == "" {
		addr = defaultMeshProxyAddr
	}
	switch strings.ToLower(cfg.Mode) {
	case "port":
		return v.serveMeshPortMode(ctx, addr, cfg)
	default: // "subdomain" or ""
		return v.serveMeshSubdomain(ctx, addr, cfg, aliases)
	}
}

// serveMeshSubdomain runs the Host-routed origin. Without TLS it also answers
// .mesh.localhost, since a public suffix never resolves to this machine.
func (v *Visor) serveMeshSubdomain(ctx context.Context, addr string, cfg *visorconfig.BrowseOriginConfig, aliases map[string]cipher.PubKey) error {
	suffix := normalizeMeshSuffix(cfg.Suffix)
	main, err := v.meshSubdomainHandler(suffix, aliases)
	if err != nil {
		return err
	}
	handler := main
	if local := desktopBrowseSuffix(cfg); local != suffix {
		lh, err := v.meshSubdomainHandler(local, aliases)
		if err != nil {
			return err
		}
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(strings.ToLower(hostWithoutPort(r.Host)), local) {
				lh.ServeHTTP(w, r)
				return
			}
			main.ServeHTTP(w, r)
		})
	}
	mux := http.NewServeMux()
	mux.Handle("/", handler)
	return serveMeshHTTP(ctx, addr, mux, cfg.TLSCert, cfg.TLSKey, v.log)
}

// desktopBrowseSuffix is the desk's browse suffix, the configured one with TLS (its cert
// names it), else .mesh.localhost.
func desktopBrowseSuffix(cfg *visorconfig.BrowseOriginConfig) string {
	if cfg.TLSCert != "" && cfg.TLSKey != "" {
		return normalizeMeshSuffix(cfg.Suffix)
	}
	return defaultMeshProxySuffix
}

// meshSubdomainHandler is the listener's handler for one suffix: proxy-status
// hosts, browse-origin hosts and mesh sites.
func (v *Visor) meshSubdomainHandler(suffix string, aliases map[string]cipher.PubKey) (http.Handler, error) {
	rp, err := v.newMeshReverseProxy(subdomainResolver(suffix, skynetweb.ResolverNames{Aliases: aliases, Lookup: v.contactNameLookup}))
	if err != nil {
		return nil, err
	}
	// status-<surface><suffix> hosts are served here so the wildcard cert covers them.
	next := meshStatusHandler(suffix, v.proxyStatusProvider(), rp)
	// The desk opens every site on its own origin, so this serves their bootstrap and service
	// worker, which relays requests to /api/browse-stream.
	if origins := v.nativeDeskOrigins(); len(origins) > 0 {
		ro, err := realorigin.Handler(realorigin.Config{
			Suffix:    suffix,
			AppOrigin: strings.Join(origins, ","),
			SWPath:    "/browse-sw.js",
			Shell:     wasmhv.BrowseBootstrapHTML,
		})
		if err != nil {
			return nil, err
		}
		next = browseOriginRouter(suffix, ro, next)
	}
	return next, nil
}

// meshStatusHandler serves status-<surface><suffix> pages, one label so the wildcard cert
// covers them. Other hosts go to next, and a nil provider disables it.
func meshStatusHandler(suffix string, status proxystatus.Provider, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != nil {
			if surface, ok := meshStatusSurface(hostWithoutPort(r.Host), suffix); ok {
				snap, serr := status.StatusSnapshot(surface)
				if serr != nil {
					snap = proxystatus.Snapshot{Surface: surface, Note: "status unavailable: " + serr.Error()}
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				if r.URL.Path == proxystatus.FragmentPath {
					_, _ = w.Write(proxystatus.RenderFragment(snap)) //nolint:errcheck,gosec // trusted server-rendered HTML, as below
					return
				}
				// G705: proxystatus.Render HTML-escapes every value (pkg/proxystatus/render.go).
				_, _ = w.Write(proxystatus.Render(snap)) //nolint:errcheck,gosec
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// meshStatusSurface reports the surface of a status-<surface><suffix> host. A multi-label
// browse host never matches.
func meshStatusSurface(host, suffix string) (proxystatus.Surface, bool) {
	h := strings.ToLower(strings.TrimSpace(host))
	sfx := strings.ToLower(suffix)
	if !strings.HasSuffix(h, sfx) {
		return "", false
	}
	label := strings.TrimSuffix(h, sfx)
	if !strings.HasPrefix(label, "status-") {
		return "", false
	}
	rest := strings.TrimPrefix(label, "status-")
	if strings.Contains(rest, ".") {
		return "", false
	}
	switch proxystatus.Surface(rest) {
	case proxystatus.SurfaceDmsg, proxystatus.SurfaceSkynet, proxystatus.SurfaceSkysocks, proxystatus.SurfaceSkywire:
		return proxystatus.Surface(rest), true
	default:
		return "", false
	}
}

// --- port mode ---------------------------------------------------------------

type meshPortEntry struct {
	key  string
	url  string
	srv  *http.Server
	port int
}

// meshPortManager hands each mesh site its own 127.0.0.1:<port> reverse-proxy
// origin from a bounded pool, with LRU eviction when the pool is full.
type meshPortManager struct {
	v         *Visor
	parentCtx context.Context
	cert, key string
	scheme    string
	base      int
	span      int

	mu     sync.Mutex
	byKey  map[string]*meshPortEntry
	byPort map[int]*meshPortEntry
	order  []string // LRU: front = least-recently-used
}

// originFor returns the loopback origin of a resolving proxy host, creating its per-site
// listener on first use.
func (m *meshPortManager) originFor(host string) (string, error) {
	pk, destPort, vhost, err := m.v.resolveBrowseHost(host, 0)
	if err != nil {
		return "", err
	}
	network := ""
	switch lh := strings.ToLower(host); {
	case strings.Contains(lh, ".skynet"):
		network = "skynet"
	case strings.Contains(lh, ".dmsg"):
		network = "dmsg"
	}
	key := fmt.Sprintf("%s|%s|%s|%d", pk.Hex(), vhost, network, destPort)
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.byKey[key]; ok {
		m.touchLocked(key)
		return e.url, nil
	}
	port, lis, err := m.listenFreeLocked()
	if err != nil {
		if len(m.order) == 0 {
			return "", err
		}
		m.evictLocked(m.order[0]) // pool full → drop LRU and retry once
		port, lis, err = m.listenFreeLocked()
		if err != nil {
			return "", err
		}
	}
	dest := pk
	rp, rerr := m.v.newMeshReverseProxy(func(string) (cipher.PubKey, uint16, string, string, error) {
		return dest, destPort, vhost, network, nil
	})
	if rerr != nil {
		_ = lis.Close() //nolint:errcheck
		return "", rerr
	}
	srv := &http.Server{Handler: rp, ErrorLog: logging.NewStdLogger(m.v.log)} //nolint:gosec // local loopback reverse proxy
	e := &meshPortEntry{key: key, url: fmt.Sprintf("%s://127.0.0.1:%d/", m.scheme, port), srv: srv, port: port}
	m.byKey[key] = e
	m.byPort[port] = e
	m.order = append(m.order, key)
	go func() {
		var serr error
		if m.cert != "" && m.key != "" {
			serr = srv.ServeTLS(lis, m.cert, m.key)
		} else {
			serr = srv.Serve(lis)
		}
		_ = serr // per-site listener closed on evict or ctx cancel
	}()
	go func() {
		<-m.parentCtx.Done()
		_ = srv.Close() //nolint:errcheck
	}()
	return e.url, nil
}

// listenFreeLocked binds the first free port in [base, base+span). Caller holds m.mu.
func (m *meshPortManager) listenFreeLocked() (int, net.Listener, error) {
	for p := m.base; p < m.base+m.span; p++ {
		if _, used := m.byPort[p]; used {
			continue
		}
		lis, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			continue // port taken by something else; try the next
		}
		return p, lis, nil
	}
	return 0, nil, fmt.Errorf("mesh port pool exhausted (%d..%d)", m.base, m.base+m.span-1)
}

// evictLocked closes and forgets one entry. Caller holds m.mu.
func (m *meshPortManager) evictLocked(key string) {
	e, ok := m.byKey[key]
	if !ok {
		return
	}
	_ = e.srv.Close() //nolint:errcheck
	delete(m.byKey, key)
	delete(m.byPort, e.port)
	for i, k := range m.order {
		if k == key {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
}

// touchLocked marks key most-recently-used. Caller holds m.mu.
func (m *meshPortManager) touchLocked(key string) {
	for i, k := range m.order {
		if k == key {
			m.order = append(append(m.order[:i:i], m.order[i+1:]...), key)
			return
		}
	}
}

// serveMeshPortMode runs the portal, where GET /open?host=<host> redirects to the site's own
// 127.0.0.1:<port> origin.
func (v *Visor) serveMeshPortMode(ctx context.Context, addr string, cfg *visorconfig.BrowseOriginConfig) error {
	if v.dmsgHTTP == nil || v.dmsgHTTP.Transport == nil {
		return fmt.Errorf("dmsg HTTP client not ready")
	}
	base := cfg.PortBase
	if base == 0 {
		base = defaultMeshPortBase
	}
	span := cfg.PortSpan
	if span <= 0 {
		span = defaultMeshPortSpan
	}
	scheme := "http"
	if cfg.TLSCert != "" && cfg.TLSKey != "" {
		scheme = "https"
	}
	mgr := &meshPortManager{
		v: v, parentCtx: ctx, cert: cfg.TLSCert, key: cfg.TLSKey, scheme: scheme,
		base: base, span: span,
		byKey: map[string]*meshPortEntry{}, byPort: map[int]*meshPortEntry{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/open", func(w http.ResponseWriter, r *http.Request) {
		h := r.URL.Query().Get("host")
		if h == "" {
			http.Error(w, "missing ?host=", http.StatusBadRequest)
			return
		}
		u, err := mgr.originFor(h)
		if err != nil {
			http.Error(w, "mesh proxy: "+err.Error(), http.StatusBadGateway)
			return
		}
		// u is not user-controlled: originFor resolves h to a PK and returns this
		// manager's own scheme://127.0.0.1:<port> origin from the local pool.
		http.Redirect(w, r, u, http.StatusFound) //nolint:gosec // G710: redirect target is a local loopback origin we minted, not tainted input
	})
	// Status hosts also work on the portal. Other paths except /open return 404.
	mux.Handle("/", meshStatusHandler(normalizeMeshSuffix(cfg.Suffix), v.proxyStatusProvider(), http.NotFoundHandler()))
	return serveMeshHTTP(ctx, addr, mux, cfg.TLSCert, cfg.TLSKey, v.log)
}

// browseOriginRouter sends hosts of one realorigin.IDLen base32 label to ro and the rest to
// next. Mesh hosts have two labels and status hosts a hyphen.
func browseOriginRouter(suffix string, ro, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isBrowseOriginHost(hostWithoutPort(r.Host), suffix) {
			ro.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isBrowseOriginHost(host, suffix string) bool {
	id, ok := realorigin.IDFromHost(strings.ToLower(host), strings.ToLower(suffix))
	if !ok || len(id) != realorigin.IDLen {
		return false
	}
	for _, c := range id {
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}
