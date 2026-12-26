package visor

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func guardStatus(guard http.Handler, method, target string, headers map[string]string) int {
	req := httptest.NewRequest(method, target, nil)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	guard.ServeHTTP(w, req)
	return w.Code
}

var okPage = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

func TestFrameGuard(t *testing.T) {
	guard := frameGuard(okPage)
	cross := map[string]string{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Site": "cross-site"}
	require.Equal(t, http.StatusForbidden, guardStatus(guard, http.MethodGet, "http://127.0.0.1:8000/", cross))
	require.Equal(t, http.StatusOK, guardStatus(guard, http.MethodGet, "http://abc.skynet/", cross))
	require.Equal(t, http.StatusOK, guardStatus(guard, http.MethodGet, "http://127.0.0.1:8000/", map[string]string{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Site": "same-site"}))
	require.Equal(t, http.StatusOK, guardStatus(guard, http.MethodGet, "http://127.0.0.1:8000/", map[string]string{"Sec-Fetch-Dest": "document", "Sec-Fetch-Site": "cross-site"}))
}

func TestLocalPagesGuard(t *testing.T) {
	guard := localPagesGuard(okPage)
	require.Equal(t, http.StatusOK, guardStatus(guard, http.MethodGet, "http://127.0.0.1:1234/health", nil))
	require.Equal(t, http.StatusOK, guardStatus(guard, http.MethodPost, "http://localhost:1234/debug/heapdump", nil))
	require.Equal(t, http.StatusForbidden, guardStatus(guard, http.MethodGet, "http://rebound.example.com:1234/skywire.log", nil))
	require.Equal(t, http.StatusForbidden, guardStatus(guard, http.MethodPost, "http://127.0.0.1:1234/debug/heapdump", map[string]string{"Origin": "http://example.com"}))
}

func TestLoginLimit(t *testing.T) {
	guard := loginLimit()(okPage)
	refused := 0
	for range 50 {
		if guardStatus(guard, http.MethodPost, "/api/login", nil) == http.StatusTooManyRequests {
			refused++
		}
	}
	require.GreaterOrEqual(t, refused, 10)
	require.Equal(t, http.StatusOK, guardStatus(guard, http.MethodPost, "/api/logout", nil))
	require.Equal(t, http.StatusOK, guardStatus(guard, http.MethodGet, "/login", nil))
}

func TestAppArgsShown(t *testing.T) {
	require.Equal(t, []string{"--srv", "pk"}, appArgsShown([]string{"--passcode", "x", "--srv", "pk", "--token", "y"}))
	require.Empty(t, appArgsShown([]string{"--token", "y"}))
}
