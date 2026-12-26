//go:build !js

package visor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/httputil"
)

// TestRequestPanicStaysInItsRequest covers the two places where a handler runs
// outside the goroutine that the HTTP server watches.
func TestRequestPanicStaysInItsRequest(t *testing.T) {
	hv := wsTestHypervisor(t)
	for name, cause := range map[string]any{"bug": "a bug", "abort": http.ErrAbortHandler} {
		t.Run(name, func(t *testing.T) {
			remote := hv.withCtx(
				func(http.ResponseWriter, *http.Request) (*httpCtx, bool) { return &httpCtx{remote: true}, true },
				func(http.ResponseWriter, *http.Request, *httpCtx) { panic(cause) })
			w := httptest.NewRecorder()
			serve := func() { remote(w, httptest.NewRequest(http.MethodGet, "/", nil)) }
			if cause == http.ErrAbortHandler {
				require.PanicsWithValue(t, http.ErrAbortHandler, serve, "the HTTP server must see the abort")
			} else {
				serve()
				require.Equal(t, http.StatusInternalServerError, w.Code)
			}

			hv.wsMux.Store(muxRef{h: httputil.Recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(cause) }))})
			res := hv.serveWSRequest(context.Background(), httptest.NewRequest(http.MethodGet, "/ws", nil),
				wsRequest{Type: "req", ID: 7, Method: http.MethodGet, Path: "/api/x"})
			require.Equal(t, http.StatusInternalServerError, res.Status)
			require.EqualValues(t, 7, res.ID)
		})
	}
}
