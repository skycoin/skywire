// Package visor pkg/visor/api_browse.go c3-vis-core
// virtual browser (the native analog of the wasm-visor's skywireVisor.fetchDmsg
// / fetchClearnet). The same browse.js engine runs in the native hypervisor UI;
// instead of the wasm JS hooks it calls these over /api/browse/*.
package visor

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0magnet/yamux"
	"golang.org/x/net/proxy"

	"github.com/0magnet/bottle/vnet"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsgweb"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynetweb"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

const browseFetchTimeout = 60 * time.Second
const browseMaxBody = 16 << 20 // 16 MiB

// browseProxyDialTimeout bounds the connect to a proxy named in
// BrowseClearnetRequest.Proxy.
const browseProxyDialTimeout = 10 * time.Second

// BrowseFetchRequest fetches a dmsg/skynet site for the HV-UI browser. Host is
// the resolving-proxy form (NOT dmsg://): a bare PK, "<pk>:<port>", "<pk>.dmsg",
// a friendly alias like "home.dmsg"/"tpd.dmsg", or "name.skynet" — resolved the
// same way the visor's resolving SOCKS5 proxy resolves http://name.dmsg.
type BrowseFetchRequest struct {
	Host   string `json:"host"`
	Port   uint16 `json:"port"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   []byte `json:"body,omitempty"`
	// Header is the request headers to send, on either the skynet or the dmsg
	// leg. A form POST to a mesh-hosted site needs its Content-Type just as a
	// clearnet one does.
	Header map[string]string `json:"header,omitempty"`
	// Scheme: "" / "auto" (skynet route first, dmsg-HTTP fallback), "skynet", or
	// "dmsg". A visor serves port 80 over BOTH a skynet mirror and dmsg (see
	// goServeSkynetMirror), so "auto" reaches the same content either way.
	Scheme string `json:"scheme,omitempty"`
}

// browseStripHost normalizes a resolving-proxy host: drops any http(s):// scheme
// and trailing path, leaving just the host[:port] the resolver keys on.
func browseStripHost(host string) string {
	host = strings.TrimSpace(host)
	host = strings.TrimPrefix(strings.TrimPrefix(host, "http://"), "https://")
	if i := strings.IndexByte(host, '/'); i >= 0 {
		host = host[:i]
	}
	return host
}

// browseAliases returns the full resolver alias map (deployment services, setup
// nodes, dmsg servers) plus this visor's own "self" alias — the same set the
// embedded dmsgweb resolving proxy resolves names against.
func (v *Visor) browseAliases() map[string]cipher.PubKey {
	aliases, _ := resolverAliasesAndDmsgServers(v)
	for label, lpk := range resolverAliasMap("", v.conf.PK) {
		if _, ok := aliases[label]; !ok {
			aliases[label] = lpk
		}
	}
	return aliases
}

// browseNames is browseAliases with the visor's contact names after them.
func (v *Visor) browseNames() skynetweb.ResolverNames {
	return skynetweb.ResolverNames{Aliases: v.browseAliases(), Lookup: v.contactNameLookup}
}

// browseHomePage renders the resolver's synthetic "home" alias directory if host
// is the reserved home label (home.dmsg / home.skynet), else returns nil. The
// home page is generated in-process and reachable ONLY through the resolver — it
// is NOT a real endpoint, so resolve+fetch would reach nothing. This mirrors the
// SOCKS5 resolving proxy's isHomeHost → serveHomeInProcess path (dmsgweb.runtime)
// so the native browser's home.dmsg matches `curl -x socks5h://… http://home.dmsg/`.
func (v *Visor) browseHomePage(host string) *visorapi.SkynetHTTPResponse {
	host = browseStripHost(host)
	for _, suffix := range []string{".dmsg", ".skynet"} {
		if dmsgweb.HomeHost(host, suffix) {
			body := v.homePage(suffix)
			return &visorapi.SkynetHTTPResponse{
				StatusCode: 200,
				Status:     "200 OK",
				Header:     map[string]string{"Content-Type": "text/html; charset=utf-8"},
				Body:       body,
			}
		}
	}
	return nil
}

// resolveBrowseHost turns a resolving-proxy host into a (PK, port). Accepts a
// bare hex PK (optionally :port), "<pk>.dmsg", or an "alias.dmsg"/"alias.skynet"
// resolved via the same alias map the dmsgweb/skynetweb resolving proxy uses.
// The reserved "home" label is handled earlier by browseHomePage (synthetic
// directory), not here.
// resolveBrowseHost resolves a browse/coin host to (pk, port, vhost). vhost is
// the readable name in a "<name>.<pk>.dmsg" form (e.g. "node.skycoin.com"),
// empty for a bare pk — callers that HTTP-over-dmsg to a vhost-routing backend
// (Caddy/nginx) MUST send it as the Host header, or the backend can't route.
func (v *Visor) resolveBrowseHost(host string, reqPort uint16) (cipher.PubKey, uint16, string, error) {
	host = browseStripHost(host)
	if host == "" {
		return cipher.PubKey{}, 0, "", fmt.Errorf("empty host")
	}
	port := uint16(80)
	if reqPort != 0 {
		port = reqPort
	}
	// Split off an optional :port up front (a hex PK never contains a colon; a
	// .dmsg/.skynet host may carry a non-80 port like :6420). The suffix match
	// below MUST be on the port-stripped host — otherwise "<host>.dmsg:6420"
	// never matches ".dmsg" and falls through to "cannot resolve" (which broke
	// the coin node's readable "node.skycoin.com.<pk>.dmsg:6420" form).
	hp := host
	if i := strings.LastIndexByte(host, ':'); i > 0 {
		// ParseUint with bitSize 16 bounds the value to a valid port, so the
		// uint16 conversion can't overflow.
		if p, err := strconv.ParseUint(host[i+1:], 10, 16); err == nil {
			hp = host[:i]
			if reqPort == 0 {
				port = uint16(p)
			}
		}
	}
	lower := strings.ToLower(hp)
	// bare hex PK, optionally with :port (handled above).
	var pk cipher.PubKey
	if err := pk.Set(hp); err == nil {
		return pk, port, "", nil
	}
	// alias.dmsg / <pk>.dmsg / <name>.<pk>.dmsg / alias.skynet
	names := v.browseNames()
	for _, suffix := range []string{".dmsg", ".skynet"} {
		if strings.HasSuffix(lower, suffix) {
			h, err := names.Parse(host, suffix)
			if err != nil {
				return cipher.PubKey{}, 0, "", err
			}
			if reqPort == 0 && h.Port != 0 {
				port = h.Port
			}
			return h.Dest, h.WebPort(port), h.Vhost, nil
		}
	}
	return cipher.PubKey{}, 0, "", fmt.Errorf("cannot resolve %q (use a pk, <pk>.dmsg, or alias.dmsg)", host)
}

// BrowseFetch performs the request over skynet and/or dmsg per Scheme, returning
// the response in the shared SkynetHTTPResponse shape.
func (v *Visor) BrowseFetch(req BrowseFetchRequest) (*visorapi.SkynetHTTPResponse, error) {
	// home.dmsg / home.skynet is the resolver's synthetic alias directory, served
	// in-process (it has no real endpoint) — handle it before resolve+fetch.
	if resp := v.browseHomePage(req.Host); resp != nil {
		return resp, nil
	}
	pk, port, _, err := v.resolveBrowseHost(req.Host, req.Port)
	if err != nil {
		return nil, fmt.Errorf("resolve %q: %w", req.Host, err)
	}
	method := req.Method
	if method == "" {
		method = "GET"
	}
	path := req.Path
	if path == "" {
		path = "/"
	}
	scheme := req.Scheme
	if scheme == "" {
		scheme = "auto"
	}

	// Self-fetch (home.dmsg and friends) has no skynet route to itself — a
	// DialRoutes to our own PK blocks for the whole timeout. The self landing
	// page is served on the dmsg:80 peer interface, so go straight to dmsg.
	if pk == v.conf.PK && (scheme == "auto" || scheme == "skynet") {
		scheme = "dmsg"
	}

	switch scheme {
	case "skynet":
		return v.SkynetHTTP(visorapi.SkynetHTTPRequest{PK: pk, Port: port, Method: method, Path: path, Body: req.Body, Header: req.Header})
	case "dmsg":
		return v.dmsgHTTPFetch(pk, port, method, path, req.Body, req.Header)
	case "auto":
		resp, err := v.SkynetHTTP(visorapi.SkynetHTTPRequest{PK: pk, Port: port, Method: method, Path: path, Body: req.Body, Header: req.Header})
		if err == nil {
			return resp, nil
		}
		// skynet route miss / no skynet web server on that port → dmsg-HTTP.
		return v.dmsgHTTPFetch(pk, port, method, path, req.Body, req.Header)
	default:
		return nil, fmt.Errorf("invalid scheme %q (use auto|skynet|dmsg)", scheme)
	}
}

func (v *Visor) dmsgHTTPFetch(pk cipher.PubKey, port uint16, method, path string, body []byte, header map[string]string) (*visorapi.SkynetHTTPResponse, error) {
	if v.dmsgHTTP == nil {
		return nil, fmt.Errorf("dmsg HTTP client not ready")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browseFetchTimeout)
	defer cancel()
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://%s:%d%s", pk.Hex(), port, path), rdr)
	if err != nil {
		return nil, err
	}
	applyBrowseHeaders(httpReq, header)
	resp, err := v.dmsgHTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("dmsg fetch: %w", err)
	}
	return readBrowseResp(resp)
}

// BrowseClearnetRequest fetches a CLEARNET url through a skysocks exit over a
// skywire route (IP-anonymous; the exit does the egress).
type BrowseClearnetRequest struct {
	// ExitPK names a skysocks exit to route the fetch through; zero means the
	// visor's default exit (the skysocks-client's server). Ignored when Proxy
	// is set.
	ExitPK cipher.PubKey `json:"exit_pk"`
	// Proxy is "[scheme://]host:port" of a proxy THIS visor dials for the
	// fetch — socks5 (default scheme), socks5h, http or https. It is the one
	// proxy setting a browser has (#4484 stage 6): "vnet:1080" and
	// "localhost:1080" name the visor's own loopback (its skysocks-client),
	// anything else a proxy the visor can reach.
	Proxy  string `json:"proxy,omitempty"`
	Method string `json:"method"`
	URL    string `json:"url"`
	Body   []byte `json:"body,omitempty"`
	// Header is the request headers to send. A POST that cannot declare its
	// Content-Type is a form the origin rejects, so the real-origin browser
	// needs these; before it, every fetch here was a bare GET.
	Header map[string]string `json:"header,omitempty"`
}

// BrowseClearnet originates a route group to the skysocks server, runs SOCKS5
// over a yamux stream, and performs the HTTP(S) request — TLS terminates here
// (system cert pool), so the exit only relays ciphertext for https.
func (v *Visor) BrowseClearnet(req BrowseClearnetRequest) (*visorapi.SkynetHTTPResponse, error) {
	if strings.TrimSpace(req.Proxy) != "" {
		return v.proxyClearnetFetch(req)
	}
	// Self-PK exit = "fall through to clearnet directly": the local visor does the
	// egress itself (a plain http.Get over the host's default route), NOT a skysocks
	// route to its own PK (which would hang dialing itself, like the home.dmsg
	// self-route). This is the opt-in non-anonymous path — the user set the browse
	// upstream proxy to the local visor's own PK. The visor fetches and the caller
	// inlines, so unlike a browser-direct iframe load it isn't blocked by the target
	// site's X-Frame-Options/frame-ancestors.
	// No exit named: use the one the visor already routes its own proxy traffic
	// through, the skysocks-client's --srv. That is what the wasm visor's
	// fetchClearnet does with an empty exit, and what the browse-API caller
	// (netscrape on the native desk) means by "auto". Routing to the zero key
	// failed with "empty remote public key", so the choice is this or an error.
	if req.ExitPK.Null() {
		pk, ok := v.browseDefaultExit()
		if !ok {
			return nil, fmt.Errorf("no proxy exit: pass exit_pk or configure skysocks-client --srv")
		}
		req.ExitPK = pk
	}
	if req.ExitPK == v.conf.PK {
		return v.directClearnetFetch(req)
	}
	if v.router == nil {
		return nil, fmt.Errorf("router not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), browseFetchTimeout)
	defer cancel()
	conn, err := v.router.DialRoutes(ctx, req.ExitPK, 0, routing.Port(skyenv.SkysocksPort), nil)
	if err != nil {
		return nil, fmt.Errorf("dial skysocks route: %w", err)
	}
	sess, err := yamux.Client(conn, yamux.DefaultConfig())
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, fmt.Errorf("yamux client: %w", err)
	}
	defer sess.Close() //nolint:errcheck
	sd, err := proxy.SOCKS5("tcp", "skysocks", nil, yamuxStreamDialer{sess})
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: &http.Transport{
			DialContext:         func(_ context.Context, network, addr string) (net.Conn, error) { return sd.Dial(network, addr) },
			TLSHandshakeTimeout: 20 * time.Second,
			TLSClientConfig:     &tls.Config{RootCAs: browseRootCAs(), MinVersion: tls.VersionTLS12},
		},
		Timeout: browseFetchTimeout,
	}
	method := req.Method
	if method == "" {
		method = "GET"
	}
	var rdr io.Reader
	if len(req.Body) > 0 {
		rdr = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, req.URL, rdr)
	if err != nil {
		return nil, err
	}
	applyBrowseHeaders(httpReq, req.Header)
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("fetch via skysocks: %w", err)
	}
	return readBrowseResp(resp)
}

// directClearnetFetch performs the request straight to the clearnet over the
// host's default network (no skysocks hop) — the self-PK browse-upstream path.
func (v *Visor) directClearnetFetch(req BrowseClearnetRequest) (*visorapi.SkynetHTTPResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), browseFetchTimeout)
	defer cancel()
	method := req.Method
	if method == "" {
		method = "GET"
	}
	var rdr io.Reader
	if len(req.Body) > 0 {
		rdr = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, req.URL, rdr)
	if err != nil {
		return nil, err
	}
	applyBrowseHeaders(httpReq, req.Header)
	resp, err := (&http.Client{Timeout: browseFetchTimeout}).Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("direct clearnet fetch: %w", err)
	}
	return readBrowseResp(resp)
}

func readBrowseResp(resp *http.Response) (*visorapi.SkynetHTTPResponse, error) {
	defer resp.Body.Close()                                         //nolint:errcheck
	body, _ := io.ReadAll(io.LimitReader(resp.Body, browseMaxBody)) //nolint:errcheck
	headers := make(map[string]string)
	for k := range resp.Header {
		headers[k] = resp.Header.Get(k)
	}
	return &visorapi.SkynetHTTPResponse{StatusCode: resp.StatusCode, Status: resp.Status, Header: headers, Body: body}, nil
}

// yamuxStreamDialer opens a fresh yamux stream per SOCKS5 Dial.
type yamuxStreamDialer struct{ sess *yamux.Session }

func (d yamuxStreamDialer) Dial(_, _ string) (net.Conn, error) { return d.sess.Open() }

// tunnelConn ties extra closers (the yamux session + the underlying route conn)
// to the lifetime of a tunneled stream, so closing the carried connection tears
// the whole skysocks tunnel down instead of leaking the route group.
type tunnelConn struct {
	net.Conn
	closers []io.Closer
}

func (c *tunnelConn) Close() error {
	err := c.Conn.Close()
	for _, cl := range c.closers {
		_ = cl.Close() //nolint:errcheck
	}
	return err
}

// skysocksDialFunc returns a raw dialer (electrum.DialFunc-shaped) that carries
// each connection through the given exit visor's skysocks-server: a skywire
// route to exitPK:skysocks, a yamux client over it, and a SOCKS5 CONNECT to the
// target host. This is the native equivalent of the wasm visor's in-tab
// skysocks-lite BTC egress — it lets the native BTC gateway reach a clearnet
// electrum server through ANOTHER visor for IP privacy, instead of egressing
// itself. The returned conn owns the yamux session + route conn (both closed on
// Close), and the electrum backend keeps ONE conn per server, so this is a
// single tunnel per (exit, electrum-server), reused across chain queries.
func (v *Visor) skysocksDialFunc(exitPK cipher.PubKey) func(network, addr string) (net.Conn, error) {
	return func(network, addr string) (net.Conn, error) {
		if v.router == nil {
			return nil, fmt.Errorf("router not available")
		}
		ctx, cancel := context.WithTimeout(context.Background(), browseFetchTimeout)
		defer cancel()
		conn, err := v.router.DialRoutes(ctx, exitPK, 0, routing.Port(skyenv.SkysocksPort), nil)
		if err != nil {
			return nil, fmt.Errorf("dial skysocks route: %w", err)
		}
		sess, err := yamux.Client(conn, yamux.DefaultConfig())
		if err != nil {
			_ = conn.Close() //nolint:errcheck
			return nil, fmt.Errorf("yamux client: %w", err)
		}
		sd, err := proxy.SOCKS5("tcp", "skysocks", nil, yamuxStreamDialer{sess})
		if err != nil {
			_ = sess.Close() //nolint:errcheck
			_ = conn.Close() //nolint:errcheck
			return nil, err
		}
		stream, err := sd.Dial(network, addr)
		if err != nil {
			_ = sess.Close() //nolint:errcheck
			_ = conn.Close() //nolint:errcheck
			return nil, fmt.Errorf("skysocks dial %s: %w", addr, err)
		}
		return &tunnelConn{Conn: stream, closers: []io.Closer{sess, conn}}, nil
	}
}

// browseDefaultExit is the exit a clearnet browse uses when the caller names
// none: the skysocks server the visor's own skysocks-client is configured
// against. False when there is no such app or it has no --srv.
func (v *Visor) browseDefaultExit() (cipher.PubKey, bool) {
	if v.conf == nil || v.conf.Launcher == nil {
		return cipher.PubKey{}, false
	}
	exit := v.GetSkysocksClientAddress()
	if exit == "" {
		exit = v.ProxyAutoExit()
	}
	var pk cipher.PubKey
	if err := pk.Set(exit); err != nil || pk.Null() {
		return cipher.PubKey{}, false
	}
	return pk, true
}

// parseBrowseProxy turns "[scheme://]host:port" into a URL the fetch dials
// through. No scheme means socks5; "vnet" and the loopback names resolve to
// 127.0.0.1 — the visor's own virtual or real loopback, where its
// skysocks-client listens.
func parseBrowseProxy(s string) (*url.URL, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty proxy address")
	}
	if !strings.Contains(s, "://") {
		s = "socks5://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("proxy %q: %w", s, err)
	}
	switch u.Scheme {
	case "socks5", "socks5h", "http", "https":
	default:
		return nil, fmt.Errorf("proxy %q: scheme must be socks5, socks5h, http or https", s)
	}
	if u.Port() == "" {
		return nil, fmt.Errorf("proxy %q: port required", s)
	}
	switch strings.ToLower(u.Hostname()) {
	case "vnet", "localhost", "::1":
		u.Host = net.JoinHostPort("127.0.0.1", u.Port())
	}
	return u, nil
}

// proxyClearnetFetch fetches req.URL through the proxy req.Proxy names, dialed
// by this visor.
// browseProxyDialer reaches the chosen proxy through vnet, so in a browser tab
// 127.0.0.1:<port> is the tab's own skysocks-client; natively it is
// net.DialTimeout.
type browseProxyDialer struct{}

func (browseProxyDialer) Dial(network, addr string) (net.Conn, error) {
	return vnet.DialTimeout(network, addr, browseProxyDialTimeout)
}

func (v *Visor) proxyClearnetFetch(req BrowseClearnetRequest) (*visorapi.SkynetHTTPResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), browseFetchTimeout)
	defer cancel()
	resp, err := v.proxyClearnetDo(ctx, req, browseFetchTimeout)
	if err != nil {
		return nil, err
	}
	return readBrowseResp(resp)
}

// proxyClearnetDo sends req through req.Proxy and returns the response with
// its body unread. timeout bounds the whole exchange, body included; zero
// leaves that to ctx (a stream the reader may take long over).
func (v *Visor) proxyClearnetDo(ctx context.Context, req BrowseClearnetRequest, timeout time.Duration) (*http.Response, error) {
	pu, err := parseBrowseProxy(req.Proxy)
	if err != nil {
		return nil, err
	}
	// One transport per proxy, shared and bounded (api_browse_client.go).
	tr, err := browseTransport(pu.String(), func() (*http.Transport, error) {
		tr := &http.Transport{
			TLSHandshakeTimeout: 20 * time.Second,
			TLSClientConfig:     &tls.Config{RootCAs: browseRootCAs(), MinVersion: tls.VersionTLS12},
		}
		switch pu.Scheme {
		case "socks5", "socks5h":
			// A proxy that does not answer (an unroutable address) must fail in
			// seconds, not after the OS connect timeout: the browser is waiting.
			sd, err := proxy.SOCKS5("tcp", pu.Host, nil, browseProxyDialer{})
			if err != nil {
				return nil, err
			}
			tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) { return sd.Dial(network, addr) }
		default:
			tr.Proxy = http.ProxyURL(pu)
			tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
				return vnet.DialTimeout(network, addr, browseProxyDialTimeout)
			}
		}
		return tr, nil
	})
	if err != nil {
		return nil, err
	}
	method := req.Method
	if method == "" {
		method = "GET"
	}
	var rdr io.Reader
	if len(req.Body) > 0 {
		rdr = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, req.URL, rdr)
	if err != nil {
		return nil, err
	}
	applyBrowseHeaders(httpReq, req.Header)
	applyPageCookies(httpReq, browseJar())
	// The client follows redirects itself, so a Set-Cookie on a redirect (a
	// login's 302 is the usual place) would reach the jar but never the page.
	// Carry each hop's onto the final response.
	var hopCookies []string
	client := &http.Client{Transport: tr, Jar: browseJar(), Timeout: timeout,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if next.Response != nil {
				hopCookies = append(hopCookies, next.Response.Header.Values("Set-Cookie")...)
			}
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		}}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("fetch via proxy %s: %w", pu.Redacted(), err)
	}
	if len(hopCookies) > 0 {
		resp.Header["Set-Cookie"] = append(hopCookies, resp.Header.Values("Set-Cookie")...)
	}
	return resp, nil
}

// applyBrowseHeaders copies the caller's request headers onto an outgoing
// browse fetch. The three clearnet paths (skysocks exit, direct, explicit
// proxy) all build their request the same way and all need it.
//
// Hop-by-hop headers are dropped (RFC 7230 §6.1): this is a NEW connection the
// visor opens, not a relayed one, so a Connection or Transfer-Encoding from the
// caller describes a hop that no longer exists. Content-Length goes too —
// net/http derives it from the body, and a stale one from the caller truncates
// or hangs the request. Host is not a header here; net/http takes it from the
// URL, which is the address actually being dialed.
func applyBrowseHeaders(httpReq *http.Request, h map[string]string) {
	for k, v := range h {
		switch strings.ToLower(k) {
		case "host", "connection", "keep-alive", "proxy-connection",
			"transfer-encoding", "upgrade", "te", "trailer", "content-length",
			// Go negotiates compression itself and hands back decoded bytes;
			// a page-set encoding would return compressed bytes no browser
			// decodes on a response a service worker built.
			"accept-encoding":
			continue
		}
		httpReq.Header.Set(k, v)
	}
}
