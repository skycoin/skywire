// Package rewardsserver pkg/deployment/rewards/server/router_test.go c3-app-rewards
package rewardsserver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestRouter builds the whole router, which panics on a conflicting pattern,
// and checks the routing rules that differ between gin and http.ServeMux.
func TestRouter(t *testing.T) {
	wd = t.TempDir()
	pk, _ := cipher.GenerateKeyPair()
	wlkeys = []cipher.PubKey{pk}
	disableTpVizAPI = true
	t.Cleanup(func() { wlkeys = nil })

	pkDir := filepath.Join(wd, "log_backups", pk.Hex())
	require.NoError(t, os.MkdirAll(pkDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(pkDir, "node-info.json"), []byte(`{}`), 0o600))

	h := buildRouter()
	do := func(method, path, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if remote != "" {
			req.RemoteAddr = remote
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	require.Equal(t, http.StatusNoContent, do(http.MethodGet, "/204", "").Code)
	require.Equal(t, http.StatusNotFound, do(http.MethodGet, "/no-such-page", "").Code)
	require.Equal(t, http.StatusMethodNotAllowed, do(http.MethodPost, "/204", "").Code)

	file := "/log-collection/file/" + pk.Hex() + "/node-info.json"
	require.Equal(t, http.StatusUnauthorized, do(http.MethodGet, file, "127.0.0.1:1").Code)
	w := do(http.MethodGet, file, pk.Hex()+":80")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.Equal(t, `{}`, w.Body.String())

	// ServeMux unescapes path values, so %2F must not reach a file path.
	require.Equal(t, http.StatusBadRequest, do(http.MethodGet, "/log-collection/file/..%2F..%2F/node-info.json", pk.Hex()+":80").Code)
	require.Equal(t, http.StatusBadRequest, do(http.MethodGet, "/node-info/..%2F..%2Fetc", pk.Hex()+":80").Code)

	w = do(http.MethodGet, "/skycoin-rewards/hist/2026-1-1/json", "")
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "invalid date format")

	// Pool share files hold reward xpubs, so only whitelisted keys may fetch them.
	require.NoError(t, os.MkdirAll(filepath.Join(wd, "hist"), 0o750))
	for _, name := range []string{"2026-01-01_pool1_shares.csv", "2026-01-01_pool2_shares.csv"} {
		require.NoError(t, os.WriteFile(filepath.Join(wd, "hist", name), []byte("xpubtest\n"), 0o600))
		other, _ := cipher.GenerateKeyPair()
		require.Equal(t, http.StatusNotFound, do(http.MethodGet, "/skycoin-rewards/hist/"+name, other.Hex()+":80").Code)
		require.Equal(t, http.StatusNotFound, do(http.MethodGet, "/skycoin-rewards/hist/"+name, "").Code)
		w = do(http.MethodGet, "/skycoin-rewards/hist/"+name, pk.Hex()+":80")
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "xpubtest\n", w.Body.String())
	}
}

// The rewards page shows the pool 2 rate of the usual exponent, and the collection
// page ends with a log that says finished.
func TestPagesShowRateAndLog(t *testing.T) {
	wd = t.TempDir()
	disableTpVizAPI = true
	require.NoError(t, os.MkdirAll(filepath.Join(wd, "hist"), 0o750))
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(wd, name), []byte(text), 0o600))
	}
	write("hist/2026-12-20_rewardtxn0.csv", "")
	write("hist/2026-12-20_stats.txt", "reward mode: presence + bandwidth\nSkycoin Per Share (Pool 1): 0.5\n"+pool2WeightLine+"0.000000001234\n")
	write("skywire-cli-log.txt", "first line\nfinished now\n")
	h := buildRouter()
	for path, want := range map[string]string{"/skycoin-rewards": "0.000000001234 SKY/weight", "/log-collection": "first line"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), want, path)
	}
}
