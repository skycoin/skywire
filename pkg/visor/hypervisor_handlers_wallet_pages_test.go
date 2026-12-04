//go:build !mobile

package visor

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/app/appserver/spec"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestWalletPagesNodeOnlyConfigured checks the cookie picks only a node the
// operator configured, and that anything else reads the default node.
func TestWalletPagesNodeOnlyConfigured(t *testing.T) {
	common, err := visorconfig.NewCommon(nil, "", nil)
	require.NoError(t, err)
	conf := visorconfig.MakeBaseConfig(common, false, &deployment.Services{}, nil)
	if conf.Launcher == nil {
		conf.Launcher = &visorconfig.Launcher{}
	}
	conf.Launcher.Apps = append(conf.Launcher.Apps,
		spec.AppConfig{Name: "skycoin-daemon", Args: []string{"skycoin", "daemon"}},
		spec.AppConfig{Name: "skycoin-daemon-fiber", Args: []string{"skycoin", "daemon", "--port", "6430"}})
	hv := &Hypervisor{visor: &Visor{conf: conf}}
	def := walletNodeDefault()

	node := func(cookie string) string {
		req := httptest.NewRequest(http.MethodGet, "/wallet/pages/", nil)
		req.AddCookie(&http.Cookie{Name: WalletPagesCoinNodeCookie, Value: url.QueryEscape(cookie), Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		return hv.walletPagesNode(req)
	}
	for cookie, want := range map[string]string{
		"":                                 def,
		"http://169.254.169.254/":          def,
		"http://169.254.169.254/latest":    def,
		"http://127.0.0.1:22/":             def,
		"http://127.0.0.1:6420@evil.test/": def,
		"gopher://127.0.0.1:6420":          def,
		strings.ToUpper(def):               def,
		"http://127.0.0.1:6420":            "http://127.0.0.1:6420",
		"http://localhost:6430/":           "http://127.0.0.1:6430",
	} {
		require.Equal(t, want, node(cookie), cookie)
	}
}

// walletPagesTestSeed is a throwaway seed. Nothing holds coins under it.
const walletPagesTestSeed = "throwaway skywire test seed never funded abandon abandon abandon"

// walletPagesNodeMock is a skycoin node without coins that notes every call.
type walletPagesNodeMock struct {
	mu    sync.Mutex
	calls []string
}

func (m *walletPagesNodeMock) fetch(method, path string, _ map[string]string, body []byte) (*coinNodeResp, error) {
	m.mu.Lock()
	m.calls = append(m.calls, method+" "+path+" "+string(body))
	m.mu.Unlock()
	p, _, _ := strings.Cut(path, "?")
	reply := "{}"
	switch p {
	case "/api/v1/health":
		// The node offers its wallet API. The pages must not use it.
		reply = `{"coin":"skycoin","open_connections":8,"wallet_api_enabled":true,"csrf_enabled":true,"blockchain":{"head":{"seq":100}}}`
	case "/api/v1/csrf":
		reply = `{"csrf_token":"node-token"}`
	case "/api/v1/balance":
		reply = `{"confirmed":{"coins":0,"hours":0},"predicted":{"coins":0,"hours":0},"addresses":{}}`
	case "/api/v1/transactions", "/api/v1/pendingTxs":
		reply = `[]`
	case "/api/v1/blockchain/progress":
		reply = `{"current":100,"highest":100,"peers":[]}`
	case "/api/v1/outputs":
		reply = `{"head":{"seq":100},"head_outputs":[],"outgoing_outputs":[],"incoming_outputs":[]}`
	}
	return &coinNodeResp{StatusCode: http.StatusOK, Header: map[string]string{"Content-Type": "application/json"}, Body: []byte(reply)}, nil
}

func (m *walletPagesNodeMock) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

// walletPagesTestWallet is a browser wallet from the throwaway seed: its
// public summary as bw.js posts it, its address, and its secret key.
func walletPagesTestWallet(t *testing.T) (summary, addr, secret string) {
	t.Helper()
	pk, sk, err := skycipher.GenerateDeterministicKeyPair([]byte(walletPagesTestSeed))
	require.NoError(t, err)
	addr = skycipher.AddressFromPubKey(pk).String()
	b, err := json.Marshal(map[string]any{
		"id": addr, "label": "Test", "type": "deterministic",
		"addresses": []map[string]any{{"address": addr, "index": 0}},
	})
	require.NoError(t, err)
	return string(b), addr, sk.Hex()
}

func walletPagesDo(t *testing.T, h http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// TestWalletPagesBrowserMode checks the pages show the browser wallet even
// when the node offers its wallet API, and that the node's wallet API and
// the pages' server wallet writes are refused.
func TestWalletPagesBrowserMode(t *testing.T) {
	node := &walletPagesNodeMock{}
	h := walletPagesHandler(node.fetch, (&Hypervisor{}).getCsrf())

	w := walletPagesDo(t, h, http.MethodGet, "/", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `data-bw-page="list"`)
	require.Contains(t, w.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'")

	for _, p := range []string{"/api/v1/wallets", "/api/v1/wallet/newSeed?entropy=128", "/api/v2/wallet/seed"} {
		require.Equal(t, http.StatusForbidden, walletPagesDo(t, h, http.MethodGet, p, nil).Code, p)
	}
	require.Equal(t, http.StatusMethodNotAllowed, walletPagesDo(t, h, http.MethodPost, "/api/v1/injectTransaction", url.Values{"rawtx": {"00"}}).Code)

	w = walletPagesDo(t, h, http.MethodGet, "/api/v1/csrf", nil)
	var tok Csrf
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	require.NoError(t, verifyCSRFToken(tok.Token), "the token is the hypervisor's, not the node's")

	for _, p := range []string{"/assets/scripts/wasm_exec.js", "/assets/scripts/skycoin-lite.wasm", "/assets/bip39-word-list.json",
		"/assets/icons/icon-192.png", "/assets/scripts/qrcode.min.js", "/favicon.ico", "/static/bw.js"} {
		require.Equal(t, http.StatusOK, walletPagesDo(t, h, http.MethodGet, p, nil).Code, p)
	}

	for _, c := range node.seen() {
		require.NotContains(t, c, "/api/v1/wallet", "the node's wallet API was called: %s", c)
		require.NotContains(t, c, "/api/v2/wallet", "the node's wallet API was called: %s", c)
	}
}

// TestWalletPagesKeepSecretsInTheBrowser sends the throwaway seed every way a
// careless client could, renders every page, and fails when the seed or the
// secret key shows in a response or reaches the node.
func TestWalletPagesKeepSecretsInTheBrowser(t *testing.T) {
	node := &walletPagesNodeMock{}
	h := walletPagesHandler(node.fetch, (&Hypervisor{}).getCsrf())
	summary, addr, secret := walletPagesTestWallet(t)
	// The stored form of the wallet, seed included, as localStorage keeps it.
	stored := strings.TrimSuffix(summary, "}") + `,"seed":"` + walletPagesTestSeed + `","nextSeed":"` + secret + `"}`

	check := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		body := w.Body.String()
		require.NotContains(t, body, walletPagesTestSeed, what)
		require.NotContains(t, body, secret, what)
		for k, vs := range w.Header() {
			for _, v := range vs {
				require.NotContains(t, v, walletPagesTestSeed, "%s header %s", what, k)
			}
		}
	}

	// The server wallet writes take a seed or a password. Every one is refused.
	for _, p := range []string{"/create/seed", "/create", "/backup/seed", "/tx/sign", "/reset", "/wallet/do/encrypt",
		"/send/review", "/send/unsigned", "/wallet/sweep/unlock", "/joint/create"} {
		w := walletPagesDo(t, h, http.MethodPost, p, url.Values{"seed": {walletPagesTestSeed}, "password": {"pw"}, "id": {"x"}})
		require.Equal(t, http.StatusForbidden, w.Code, p)
		check("POST "+p, w)
	}

	// The browser wallet writes, given the stored form instead of the summary.
	for _, p := range []string{"/bw/list", "/hw/list", "/bw/history", "/bw/outputs", "/bw/pending"} {
		w := walletPagesDo(t, h, http.MethodPost, p, url.Values{"wallets": {"[" + stored + "]"}})
		require.Equal(t, http.StatusOK, w.Code, p)
		check("POST "+p, w)
	}
	for _, p := range []string{"/bw/wallet/view", "/bw/txns", "/bw/send/sources", "/bw/joint/outputs", "/tx/review"} {
		w := walletPagesDo(t, h, http.MethodPost, p, url.Values{"wallet": {stored}, "rawtx": {"00"}})
		require.Equal(t, http.StatusOK, w.Code, p)
		check("POST "+p, w)
	}
	w := walletPagesDo(t, h, http.MethodPost, "/bw/list", url.Values{"wallets": {"[" + summary + "]"}})
	require.Contains(t, w.Body.String(), addr, "the wallet list shows the wallet's address")

	for _, p := range []string{"/", "/history", "/settings", "/outputs", "/pending", "/status", "/statusbar", "/tx", "/hw",
		"/bw/wallet?id=" + addr, "/bw/new", "/bw/load", "/bw/send?id=" + addr, "/bw/app-password", "/backup", "/new", "/load"} {
		w := walletPagesDo(t, h, http.MethodGet, p, nil)
		require.Less(t, w.Code, http.StatusInternalServerError, p)
		check("GET "+p, w)
	}

	for _, c := range node.seen() {
		require.NotContains(t, c, walletPagesTestSeed, "the seed reached the node")
		require.NotContains(t, c, secret, "the secret key reached the node")
	}
}

// TestWalletPagesRoute checks wallet/pages/ in the wallet mount, which needs
// no skycoin-web app and works without a visor behind the hypervisor.
func TestWalletPagesRoute(t *testing.T) {
	h := (&Hypervisor{}).walletHandler()

	w := httptest.NewRecorder()
	h(w, walletReq("pages"))
	require.Equal(t, http.StatusSeeOther, w.Code)
	require.Equal(t, "pages/", w.Header().Get("Location"))

	w = httptest.NewRecorder()
	h(w, walletReq("pages/"))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `<base href="./"`)
	require.Contains(t, w.Body.String(), `data-bw-page="list"`)

	w = httptest.NewRecorder()
	h(w, walletReq("pages/api/v1/health"))
	require.Equal(t, http.StatusBadGateway, w.Code, "no visor, no node")

	// A cross-site write is refused before it reaches the pages.
	req := httptest.NewRequest(http.MethodPost, "/wallet/pages/bw/list", strings.NewReader("wallets=[]"))
	req.SetPathValue("rest", "pages/bw/list")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	h(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
}
