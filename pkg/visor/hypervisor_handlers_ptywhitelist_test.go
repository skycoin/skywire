package visor

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestPtyWhitelistRoutes lists, adds and removes keys as the Android app
// does, and checks an implicit key cannot be removed.
func TestPtyWhitelistRoutes(t *testing.T) {
	v, path, hvPK := newPtyWhitelistVisor(t)
	v.opts.NoCSRF = true
	hv := &Hypervisor{
		c:        visorconfig.HypervisorConfig{PK: v.conf.PK},
		visor:    v,
		mu:       new(sync.RWMutex),
		selfConn: Conn{API: &ui2PtyWhitelistAPI{v: v}},
	}
	r := httputil.NewRouter()
	hv.ptyWhitelistRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	url := srv.URL + "/visors/" + v.conf.PK.Hex() + "/pty-whitelist"

	do := func(method, body string) (int, visorapi.PtyWhitelist, string) {
		req, err := http.NewRequest(method, url, strings.NewReader(body))
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close() //nolint:errcheck,gosec
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var wl visorapi.PtyWhitelist
		if resp.StatusCode == http.StatusOK {
			require.NoError(t, json.Unmarshal(b, &wl), string(b))
		}
		return resp.StatusCode, wl, string(b)
	}

	code, wl, body := do(http.MethodGet, "")
	require.Equal(t, http.StatusOK, code, body)
	require.True(t, ptyWhitelistEntryOf(&wl, hvPK).Implicit)
	require.True(t, ptyWhitelistEntryOf(&wl, v.conf.PK).Implicit)

	a, _ := cipher.GenerateKeyPair()
	code, wl, body = do(http.MethodPost, `{"op":"add","pks":["`+a.Hex()+`"]}`)
	require.Equal(t, http.StatusOK, code, body)
	require.False(t, ptyWhitelistEntryOf(&wl, a).Implicit)
	require.Equal(t, []cipher.PubKey{a}, ptyWhitelistOnDisk(t, path))
	require.True(t, ptyWhitelistAllowed(t, v, a))

	code, _, body = do(http.MethodPost, `{"op":"rm","pks":["`+hvPK.Hex()+`"]}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Contains(t, body, "hv rm")
	require.True(t, ptyWhitelistAllowed(t, v, hvPK))

	code, _, _ = do(http.MethodPost, `{"op":"clear"}`)
	require.Equal(t, http.StatusBadRequest, code)
	code, _, _ = do(http.MethodPost, `{"op":"add","pks":["nope"]}`)
	require.Equal(t, http.StatusBadRequest, code)

	code, _, body = do(http.MethodPost, `{"op":"rm","pks":["`+a.Hex()+`"]}`)
	require.Equal(t, http.StatusOK, code, body)
	require.Empty(t, ptyWhitelistOnDisk(t, path))
	require.False(t, ptyWhitelistAllowed(t, v, a))
}
