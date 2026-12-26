// Package visor pkg/visor/api_browse.go c3-vis-core
// Native browser fetch API served at /api/browse/*, the counterpart of the wasm visor's
// fetchDmsg and fetchClearnet.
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

// BrowseFetchRequest fetches a dmsg or skynet site. Host is the resolving proxy form (not
// dmsg://), such as a PK, "<pk>.dmsg", "home.dmsg" or "name.skynet".
type BrowseFetchRequest struct {
	Host   string `json:"host"`
	Port   uint16 `json:"port"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   []byte `json:"body,omitempty"`
	// Header is the request headers to send on either leg, as a form POST needs its
	// Content-Type.
	Header map[string]string `json:"header,omitempty"`
	// Scheme is "" or "auto" (skynet first, then dmsg-HTTP), "skynet" or "dmsg".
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

// browseAliases returns the resolver alias map plus "self", the same names the dmsgweb proxy
// resolves.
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

// browseHomePage renders the synthetic home.dmsg or home.skynet directory, else nil. It is
// not a real endpoint, so it cannot be fetched.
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

// resolveBrowseHost maps a proxy host to (pk, port, vhost). Send a non-empty vhost as the
// Host header, or a vhost-routing backend cannot route.
func (v *Visor) resolveBrowseHost(host string, reqPort uint16) (cipher.PubKey, uint16, string, error) {
	host = browseStripHost(host)
	if host == "" {
		return cipher.PubKey{}, 0, "", fmt.Errorf("empty host")
	}
	port := uint16(80)
	if reqPort != 0 {
		port = reqPort
	}
	// Split off the port first, or the .dmsg and .skynet suffix match fails on "host.dmsg:6420".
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

	// There is no skynet route to our own PK (the dial would time out), so use dmsg.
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
	// ExitPK is the skysocks exit, zero for the visor's default. It is ignored when Proxy is
	// set.
	ExitPK cipher.PubKey `json:"exit_pk"`
	// Proxy is "[scheme://]host:port" (socks5 default, socks5h, http, https) dialed by this
	// visor. "vnet" and "localhost" mean its own loopback (#4484).
	Proxy  string `json:"proxy,omitempty"`
	Method string `json:"method"`
	URL    string `json:"url"`
	Body   []byte `json:"body,omitempty"`
	// Header is the request headers to send. A POST needs its Content-Type or the origin rejects
	// it.
	Header map[string]string `json:"header,omitempty"`
}

// BrowseClearnet does the HTTP(S) request through a skysocks exit. TLS ends here, so for
// https the exit only relays ciphertext.
func (v *Visor) BrowseClearnet(req BrowseClearnetRequest) (*visorapi.SkynetHTTPResponse, error) {
	if strings.TrimSpace(req.Proxy) != "" {
		return v.proxyClearnetFetch(req)
	}
	// Our own PK as exit means direct, non-anonymous egress, since a route to ourselves hangs.
	// No exit means the skysocks-client's --srv.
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

// tunnelConn closes the yamux session and route conn with the stream, so the route group
// does not leak.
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

// skysocksDialFunc dials through exitPK's skysocks server, so a clearnet electrum server
// does not see our IP. Closing the conn closes the tunnel.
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

// browseDefaultExit is the skysocks-client's --srv exit, false if there is none.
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

// parseBrowseProxy turns "[scheme://]host:port" into a URL. The default is socks5, and
// "vnet" and loopback names map to 127.0.0.1.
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

// browseProxyDialer reaches the proxy through vnet, so in a browser 127.0.0.1 is the tab's
// own skysocks-client. Natively it is net.DialTimeout.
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

// proxyClearnetDo sends req through req.Proxy, leaving the body unread. timeout covers the
// body, and zero leaves the limit to ctx.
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
	// Redirects are followed here, so carry each hop's Set-Cookie to the final response.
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

// applyBrowseHeaders copies request headers, dropping hop-by-hop headers (RFC 7230 §6.1) and
// Content-Length, which net/http sets itself.
func applyBrowseHeaders(httpReq *http.Request, h map[string]string) {
	for k, v := range h {
		switch strings.ToLower(k) {
		case "host", "connection", "keep-alive", "proxy-connection",
			"transfer-encoding", "upgrade", "te", "trailer", "content-length",
			// Go decodes compression itself, so a page-set encoding would return undecoded bytes.
			"accept-encoding":
			continue
		}
		httpReq.Header.Set(k, v)
	}
}
