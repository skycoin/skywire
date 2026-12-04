//go:build !mobile

package visor

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	wasmtinygo "github.com/skycoin/skycoin/src/skycoin-lite/wasm-tinygo"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/wallet/coins"
)

// walletReq builds a request whose {rest} path value is rest, as the
// /wallet/{rest...} route delivers it to walletHandler.
func walletReq(rest string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/wallet/"+rest, nil)
	req.SetPathValue("rest", rest)
	return req
}

// TestWalletHandlerRouting covers the multicoin routing decisions added to the
// native wallet handler (the /coin/<index> server-proxy model). The paths that
// need a live visor/gateway (coin 0 node proxy, coin 1 electrum) aren't
// exercised here — only the classification is.
func TestWalletHandlerRouting(t *testing.T) {
	hv := &Hypervisor{}
	h := hv.walletHandler()

	t.Run("coins returns the registry", func(t *testing.T) {
		w := httptest.NewRecorder()
		h(w, walletReq("coins"))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "json") {
			t.Errorf("Content-Type=%q, want json", ct)
		}
		var got []coins.Coin
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("body not the coin registry JSON: %v", err)
		}
		if len(got) != len(coins.Registry) || got[1].CoinSymbol != "BTC" {
			t.Fatalf("unexpected registry: %s", w.Body.String())
		}
	})

	t.Run("unknown coin index → 404", func(t *testing.T) {
		w := httptest.NewRecorder()
		h(w, walletReq("coin/9/api/v1/health"))
		if w.Code != http.StatusNotFound {
			t.Errorf("status=%d, want 404 for unknown coin", w.Code)
		}
	})

	t.Run("added coins need the skycoin-web app", func(t *testing.T) {
		w := httptest.NewRecorder()
		h(w, walletReq("coins/custom"))
		if w.Code != http.StatusNotFound {
			t.Errorf("status=%d, want 404 without the app", w.Code)
		}
	})

	t.Run("non-numeric coin index → 400", func(t *testing.T) {
		w := httptest.NewRecorder()
		h(w, walletReq("coin/x/api/v1/health"))
		if w.Code != http.StatusBadRequest {
			t.Errorf("status=%d, want 400 for invalid index", w.Code)
		}
	})

	t.Run("config page served", func(t *testing.T) {
		w := httptest.NewRecorder()
		h(w, walletReq("config"))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<") {
			t.Errorf("config page not served: status=%d", w.Code)
		}
	})

	t.Run("the old wallet page sends a browser to the dashboard's", func(t *testing.T) {
		for _, rest := range []string{"", "index.html"} {
			w := httptest.NewRecorder()
			h(w, walletReq(rest))
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "../angular/#/wallet" {
				t.Errorf("%q: status=%d location=%q, want 303 to ../angular/#/wallet", rest, w.Code, w.Header().Get("Location"))
			}
		}
	})

	t.Run("bundle assets are gone", func(t *testing.T) {
		w := httptest.NewRecorder()
		h(w, walletReq("assets/scripts/skycoin-lite.wasm"))
		if w.Code != http.StatusNotFound {
			t.Errorf("status=%d, want 404", w.Code)
		}
	})
}

// TestDashboardWalletCipher checks the cipher the dashboard's wallet route
// loads: Go's wasm loader, and the TinyGo skycoin-lite sent as embedded
// (gzipped) to a browser that accepts that, inflated otherwise.
func TestDashboardWalletCipher(t *testing.T) {
	h := (&Hypervisor{}).walletCipherHandler()

	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, "/assets/scripts/wasm_exec.js", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "javascript") || w.Body.Len() == 0 {
		t.Fatalf("wasm_exec.js: status=%d ct=%q len=%d", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}

	req := httptest.NewRequest(http.MethodGet, "/assets/scripts/skycoin-lite.wasm", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	w = httptest.NewRecorder()
	h(w, req)
	if w.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(w.Body.Bytes(), wasmtinygo.WasmFileGz) {
		t.Fatalf("gzip request: encoding=%q, body is not the embedded gzip", w.Header().Get("Content-Encoding"))
	}

	w = httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, "/assets/scripts/skycoin-lite.wasm", nil))
	if w.Header().Get("Content-Encoding") != "" || !bytes.HasPrefix(w.Body.Bytes(), []byte("\x00asm")) {
		t.Fatalf("plain request: encoding=%q, body starts %q, want a raw wasm module", w.Header().Get("Content-Encoding"), w.Body.Bytes()[:min(4, w.Body.Len())])
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/wasm" {
		t.Errorf("content type %q, want application/wasm (instantiateStreaming requires it)", ct)
	}
}

// TestWalletRequiresSession checks that the wallet proxy needs a login when
// auth is on, while the static cipher stays public.
func TestWalletRequiresSession(t *testing.T) {
	config := visorconfig.MakeConfig()
	config.EnableAuth = true
	config.FillDefaults()
	config.DBPath = filepath.Join(t.TempDir(), "users_wallet.db")

	addr, client, closeFn := makeStartNode(t, config)
	defer closeFn()

	for path, want := range map[string]int{
		"/wallet/coins":                     http.StatusUnauthorized,
		"/wallet/coin/0/api/v1/health":      http.StatusUnauthorized,
		"/wallet/pages/":                    http.StatusUnauthorized,
		"/wallet/pages/api/v1/health":       http.StatusUnauthorized,
		"/assets/scripts/wasm_exec.js":      http.StatusOK,
		"/assets/scripts/skycoin-lite.wasm": http.StatusOK,
	} {
		resp, err := client.Get("https://" + addr + path)
		require.NoError(t, err)
		_ = resp.Body.Close() //nolint:errcheck
		require.Equal(t, want, resp.StatusCode, path)
	}
}

// TestWalletHandlerUI2 covers skycoin-web's pages under /wallet/web/, which
// go to the app at its root only while it runs.
func TestWalletHandlerUI2(t *testing.T) {
	h := (&Hypervisor{}).walletHandler()
	paths := []string{"web/", "web/send", "web/static/ui2.css", "web/assets/scripts/wasm_exec.js", "web/api/v1/csrf", "web/favicon.ico"}

	for _, rest := range paths {
		w := httptest.NewRecorder()
		h(w, walletReq(rest))
		require.Equal(t, http.StatusNotFound, w.Code, "%s without the app", rest)
	}

	app := &recordingApp{}
	launcher.RegisterHTTPHandler(skyenv.SkycoinWebName, app)
	defer launcher.ClearHTTPHandler(skyenv.SkycoinWebName, app)

	for _, rest := range paths {
		w := httptest.NewRecorder()
		h(w, walletReq(rest))
		require.Equal(t, http.StatusTeapot, w.Code, rest)
	}
	require.Equal(t, []string{"/", "/send", "/static/ui2.css", "/assets/scripts/wasm_exec.js", "/api/v1/csrf", "/favicon.ico"}, app.got)

	for rest, want := range map[string]string{
		"web":             "web/",
		"ui2/send":        "../../wallet/web/send",
		"web/angular/":    "../../../angular/#/wallet",
		"web/angular/x/y": "../../../../angular/#/wallet",
	} {
		w := httptest.NewRecorder()
		h(w, walletReq(rest))
		require.Equal(t, want, w.Header().Get("Location"), rest)
	}

	w := httptest.NewRecorder()
	h(w, walletReq(""))
	require.Equal(t, "../angular/#/wallet", w.Header().Get("Location"), "the wallet page is still the dashboard's")
}

// recordingApp stands in for the skycoin-web app, noting each path it gets.
type recordingApp struct{ got []string }

func (a *recordingApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.got = append(a.got, r.URL.Path)
	w.WriteHeader(http.StatusTeapot)
}

var walletConfigJSStringRE = regexp.MustCompile(`"((?:[^"\\\n]|\\.)*)"|'((?:[^'\\\n]|\\.)*)'`)

// TestWalletConfigZH renders the wallet config page in Chinese with no
// English left in its markup or in the strings its script shows.
func TestWalletConfigZH(t *testing.T) {
	req := walletReq("config")
	req.URL.RawQuery = "lang=zh"
	w := httptest.NewRecorder()
	(&Hypervisor{}).walletHandler()(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	page := w.Body.String()
	require.Contains(t, page, "钱包存储")
	require.NotContains(t, page, "[[")
	require.NotContains(t, page, "wallet-config.")
	require.Empty(t, ui2EnglishWords(page, "Skysocks", "skysocks", "server", "electrum", "skycoin", "web",
		"seed", "bip", "BTC", "base", "dmsg", "name", "mono", "proxyreq", "proxynote", "ssl", "http", "self", "wallets",
		"lite", "client", "hex", "IP", "URL", "API"))
	_, script, ok := strings.Cut(page, "<script>")
	require.True(t, ok)
	for _, m := range walletConfigJSStringRE.FindAllStringSubmatch(script, -1) {
		s := m[1] + m[2]
		if strings.Contains(s, " ") && regexp.MustCompile(`\b(the|to|a|no|pick|open|set|found|failed|from|Enter)\b`).MatchString(s) {
			t.Errorf("English string in the wallet config script: %q", s)
		}
	}
}
