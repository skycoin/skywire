//go:build !mobile

// Package visor pkg/visor/hypervisor_handlers_wallet_pages.go c3-vis-core
package visor

// The built-in wallet at wallet/pages/: skycoin's own server rendered wallet
// (github.com/skycoin/skycoin/src/ui2) in its browser wallet mode, with no
// skycoin-web process. Its wallets stay in the browser's localStorage in the
// Angular wallet's format, so a wallet made at #/wallet opens here too. Keys
// are derived and transactions signed in the page by the same TinyGo cipher
// the Angular wallet loads (static/bw.js in that package). The server renders
// balances, addresses, transactions and outputs from the public addresses the
// page posts, and reads the node through the dmsg proxy the Angular wallet
// uses. See docs/design/gui-app-serving-modes.md.

import (
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/skycoin/skycoin/src/api"
	skycoinweb "github.com/skycoin/skycoin/src/skycoin-web/src/gui"
	skycoinui2 "github.com/skycoin/skycoin/src/ui2"

	"github.com/skycoin/skywire/pkg/app/appserver/spec"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// WalletPagesCoinNodeCookie names the coin node the built-in wallet reads,
// set by the wallet config page beside localStorage["skywire-coin-node"].
const WalletPagesCoinNodeCookie = "skywire-coin-node"

// walletNodeFetch calls one skycoin node API path, as Visor.coinNodeFetch does
// for a chosen backend.
type walletNodeFetch func(method, path string, header map[string]string, body []byte) (*coinNodeResp, error)

// walletPages serves wallet/pages/<rest>. rest starts with "/".
func (hv *Hypervisor) walletPages(w http.ResponseWriter, r *http.Request, rest string) {
	backend := hv.walletPagesNode(r)
	fetch := func(method, path string, header map[string]string, body []byte) (*coinNodeResp, error) {
		if hv.visor == nil {
			return nil, errWalletVisorNotReady
		}
		return hv.visor.coinNodeFetch(backend, method, path, header, body)
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path, r2.URL.RawPath = rest, ""
	hv.csrfGuard(walletPagesHandler(fetch, hv.getCsrf())).ServeHTTP(w, r2)
}

var errWalletVisorNotReady = errors.New("visor not ready")

// walletPagesNode is the node the pages read: the one the cookie names when
// the operator configured it, the deployment default otherwise.
func (hv *Hypervisor) walletPagesNode(r *http.Request) string {
	chosen := ""
	if c, err := r.Cookie(WalletPagesCoinNodeCookie); err == nil {
		if v, err := url.QueryUnescape(c.Value); err == nil {
			chosen = v
		}
	}
	var apps []spec.AppConfig
	if hv.visor != nil && hv.visor.conf != nil && hv.visor.conf.Launcher != nil {
		apps = hv.visor.conf.Launcher.Apps
	}
	return walletNodeConfigured(chosen, walletNodesConfigured(apps))
}

// walletNodesConfigured are the nodes the operator configured: the
// deployment's default node, first, and each skycoin-daemon app of the visor
// at http://127.0.0.1:<port>, as the Angular wallet tab's "use local" sets it.
func walletNodesConfigured(apps []spec.AppConfig) []string {
	nodes := []string{walletNodeDefault()}
	for _, a := range apps {
		if a.Name == skyenv.SkycoinDaemonName || strings.HasPrefix(a.Name, skyenv.SkycoinDaemonName+"-") {
			nodes = append(nodes, "http://127.0.0.1:"+strconv.Itoa(walletDaemonPort(a.Args)))
		}
	}
	return nodes
}

// walletDaemonPort is a skycoin-daemon app's --port, 6420 when unset, read as
// parseDaemonPort in the Angular wallet tab does.
func walletDaemonPort(args []string) int {
	for i, a := range args {
		v, ok := strings.CutPrefix(a, "--port=")
		if !ok && (a == "--port" || a == "-p") && i+1 < len(args) {
			v, ok = args[i+1], true
		}
		if n, err := strconv.Atoi(v); ok && err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return 6420
}

// walletNodeConfigured is the entry of nodes that chosen names by scheme and
// host, or nodes[0] when none does. The answer is always an entry of nodes, so
// a request never names the host the hypervisor fetches from.
func walletNodeConfigured(chosen string, nodes []string) string {
	want, ok := walletNodeKey(chosen)
	for _, n := range nodes {
		if k, okN := walletNodeKey(n); ok && okN && k == want {
			return n
		}
	}
	return nodes[0]
}

// walletNodeKey is the lowercased scheme and host of a node address. A bare
// host is taken as http, and localhost as 127.0.0.1.
func walletNodeKey(node string) (string, bool) {
	node = strings.TrimSpace(node)
	if node == "" {
		return "", false
	}
	if !strings.Contains(node, "://") {
		node = "http://" + node
	}
	u, err := url.Parse(node)
	if err != nil || u.Host == "" {
		return "", false
	}
	host := strings.ToLower(u.Host)
	if h, p, err := net.SplitHostPort(host); err == nil && h == "localhost" {
		host = net.JoinHostPort("127.0.0.1", p)
	}
	return strings.ToLower(u.Scheme) + "://" + host, true
}

// walletPagesWrites are the only writes the pages take. They carry public
// data: the addresses and labels of browser wallets, and transactions the
// page built or signed. The node's own wallet routes, which take seeds and
// passwords, are refused.
var walletPagesWrites = map[string]bool{"/hw/list": true, "/tx/review": true, "/tx/broadcast": true}

// walletPagesHandler is the pages and what they load relative to the mount:
// the node API at api/, the cipher and the skycoin-web assets at assets/.
func walletPagesHandler(fetch walletNodeFetch, csrf http.Handler) http.Handler {
	node := walletPagesNodeAPI(fetch)
	pages := skycoinui2.Handler(walletPagesNodeClient{api.HandlerClient(node, "localhost")},
		skycoinui2.Options{Classic: "../../angular/#/wallet"})
	pages = api.CSPHandler(pages, walletPagesCSP)
	cipher := (&Hypervisor{}).walletCipherHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		switch {
		case read && p == "/api/v1/csrf":
			// The pages' writes come back to this hypervisor, so the token is its own.
			csrf.ServeHTTP(w, r)
		case strings.HasPrefix(p, "/api/"):
			if !read {
				// The page reads the node directly. It writes only through the pages.
				http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
				return
			}
			node.ServeHTTP(w, r)
		case read && (p == "/assets/scripts/wasm_exec.js" || p == "/assets/scripts/skycoin-lite.wasm"):
			cipher.ServeHTTP(w, r)
		case read && (strings.HasPrefix(p, "/assets/") || p == "/favicon.ico"):
			walletPagesAssets().ServeHTTP(w, r)
		case read:
			pages.ServeHTTP(w, r)
		case r.Method == http.MethodPost && (strings.HasPrefix(p, "/bw/") || walletPagesWrites[p]):
			pages.ServeHTTP(w, r)
		default:
			http.Error(w, "the built-in wallet keeps its wallets in the browser and does not take this request", http.StatusForbidden)
		}
	})
}

// walletPagesCSP is skycoin's policy for these pages, framed by the
// hypervisor's own wallet tab.
var walletPagesCSP = strings.Replace(api.ContentSecurityPolicy, "frame-ancestors 'none'", "frame-ancestors 'self'", 1)

// walletPagesAssets serves the icons, QR code script and bip39 word list the
// pages take from skycoin-web's build, embedded in the skycoin module.
var walletPagesAssets = sync.OnceValue(func() http.Handler {
	dist, err := fs.Sub(skycoinweb.DistFS, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	return http.FileServerFS(dist)
})

// walletPagesNodeAPI forwards the node API to fetch, except the node's
// wallet API, which would keep wallets and their seeds on the node.
func walletPagesNodeAPI(fetch walletNodeFetch) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/") {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(p, "/api/v1/wallet") || strings.HasPrefix(p, "/api/v2/wallet") {
			// 403 is how a node without the wallet API answers (src/api).
			http.Error(w, "403 Forbidden - the built-in wallet keeps its wallets in the browser", http.StatusForbidden)
			return
		}
		if r.URL.RawQuery != "" {
			p += "?" + r.URL.RawQuery
		}
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20)) //nolint:errcheck
		}
		header := map[string]string{}
		for _, k := range []string{"Content-Type", "X-CSRF-Token"} {
			if v := r.Header.Get(k); v != "" {
				header[k] = v
			}
		}
		resp, err := fetch(r.Method, p, header, body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		walletWriteResp(w, resp.StatusCode, resp.Header, resp.Body)
	})
}

// walletPagesNodeClient is the node as the pages see it: one without the
// wallet API, so every page is the browser wallet one. An unreachable node
// reads as one with no peers, which keeps the browser wallets listed; their
// balances then show the node's error.
type walletPagesNodeClient struct {
	*api.Client
}

// Health is the node's health with the wallet API reported off.
func (c walletPagesNodeClient) Health() (*api.HealthResponse, error) {
	h, err := c.Client.Health()
	if err != nil {
		return &api.HealthResponse{}, nil //nolint:nilerr // see the type comment
	}
	h.WalletAPIEnabled = false
	return h, nil
}
