// Package visor pkg/visor/api_browse_client.go c3-vis-core
package visor

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Browse fetches reuse one bounded transport per proxy, as unbounded kept-alive conns hang
// skysocks-client. The cookie jar keeps logins, since the frame cannot.
const (
	browseMaxIdleConns        = 16
	browseMaxIdleConnsPerHost = 4
	browseIdleConnTimeout     = 30 * time.Second
)

var browseShared struct {
	mu sync.Mutex
	tr map[string]*http.Transport
}

// browseTransport returns the shared transport for the proxy named key,
// building it with mk on first use. A failed build is not kept.
func browseTransport(key string, mk func() (*http.Transport, error)) (*http.Transport, error) {
	browseShared.mu.Lock()
	defer browseShared.mu.Unlock()
	if tr, ok := browseShared.tr[key]; ok {
		return tr, nil
	}
	if browseShared.tr == nil {
		browseShared.tr = make(map[string]*http.Transport)
	}
	tr, err := mk()
	if err != nil {
		return nil, err
	}
	tr.MaxIdleConns = browseMaxIdleConns
	tr.MaxIdleConnsPerHost = browseMaxIdleConnsPerHost
	tr.IdleConnTimeout = browseIdleConnTimeout
	tr.ForceAttemptHTTP2 = true
	browseShared.tr[key] = tr
	return tr, nil
}

// browsePageCookieHeader carries the page's own cookies, read by the service worker, which a
// browser never shows the Cookie header.
const browsePageCookieHeader = "X-Realorigin-Cookie"

// applyPageCookies turns the page's cookies into the request's Cookie header,
// leaving out any the jar will add itself, so a cookie is never sent twice.
func applyPageCookies(req *http.Request, jar http.CookieJar) {
	raw := req.Header.Get(browsePageCookieHeader)
	req.Header.Del(browsePageCookieHeader)
	if raw == "" {
		return
	}
	have := map[string]bool{}
	if jar != nil {
		for _, c := range jar.Cookies(req.URL) {
			have[c.Name] = true
		}
	}
	page, err := http.ParseCookie(raw)
	if err != nil {
		return
	}
	for _, c := range page {
		if !have[c.Name] {
			req.AddCookie(c)
		}
	}
}

// defaultBrowseProxy is this visor's resolving proxy (dmsg_web), used when a request names
// no proxy.
func (v *Visor) defaultBrowseProxy() (string, bool) {
	dw := v.conf.DmsgWeb
	if dw == nil || !dw.Enable {
		return "", false
	}
	port := dw.ProxyPort
	if port == 0 {
		port = visorconfig.DefaultDmsgWebProxyPort
	}
	host := dw.ProxyAddr
	switch host {
	case "", "0.0.0.0", "::", "[::]", "*":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.FormatUint(uint64(port), 10)), true
}

// nativeDeskOrigins are the only page origins a browse frame may take orders from, the
// loopback spellings and the configured host.
func (v *Visor) nativeDeskOrigins() []string {
	hc := v.conf.Hypervisor
	if hc == nil {
		return nil
	}
	host, port, err := net.SplitHostPort(hc.EffectiveDeskAddr())
	if err != nil || port == "" {
		return nil
	}
	out := []string{"http://127.0.0.1:" + port, "http://localhost:" + port, "http://[::1]:" + port}
	switch host {
	case "", "0.0.0.0", "::", "127.0.0.1", "localhost", "::1":
	default:
		out = append(out, "http://"+net.JoinHostPort(host, port))
	}
	return out
}
