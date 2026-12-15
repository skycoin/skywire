package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPageServed serves the ui2 chat page from skychat's own mux, with the
// hypervisor paths its script calls answered here too.
func TestPageServed(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/history", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, []any{}) })
	registerPageHandlers(mux)
	t.Cleanup(func() {
		pageMuxMu.Lock()
		pageMux = nil
		pageMuxMu.Unlock()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string) (int, string, http.Header) {
		resp, err := noRedirect.Get(srv.URL + path)
		require.NoError(t, err)
		defer resp.Body.Close() //nolint:errcheck
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(b), resp.Header
	}

	code, _, hdr := get("/")
	require.Equal(t, http.StatusSeeOther, code)
	pk := pagePK()
	require.Equal(t, "visors/"+pk+"/chat", hdr.Get("Location"))

	code, body, _ := get("/visors/" + pk + "/chat")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `id="chat-list"`)
	require.Contains(t, body, `<span>Skychat</span>`)
	require.NotContains(t, body, `class="tabs"`, "no visor tabs around skychat's own page")
	require.NotContains(t, body, `id="chat-pw"`, "no password control without a visor to keep it")

	code, body, _ = get("/static/ui2.css")
	require.Equal(t, http.StatusOK, code)
	require.True(t, strings.Contains(body, ".tg-main"))

	code, body, _ = get("/api/visors/" + pk + "/skychat/proxy/history")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "[]", strings.TrimSpace(body))

	code, body, _ = get("/api/csrf")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"csrf_token"`)
}
