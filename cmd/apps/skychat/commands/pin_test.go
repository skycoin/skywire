package commands

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPinsHandler(t *testing.T) {
	old := pinStore
	t.Cleanup(func() { pinStore = old })
	openPinStore(filepath.Join(t.TempDir(), "pins.json"))
	require.NotNil(t, pinStore)

	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		pinsHandler(w, httptest.NewRequest(http.MethodPost, "/pins", strings.NewReader(body)))
		return w
	}
	require.Equal(t, http.StatusOK, post(`{"key":"g1","pinned":true}`).Code)
	w := post(`{"key":"02aa","pinned":true}`)
	require.Contains(t, w.Body.String(), `"pinned":["02aa","g1"]`)
	w = post(`{"key":"g1","pinned":false}`)
	require.Contains(t, w.Body.String(), `"pinned":["02aa"]`)
	require.Equal(t, http.StatusBadRequest, post(`{}`).Code)

	w = httptest.NewRecorder()
	pinsHandler(w, httptest.NewRequest(http.MethodGet, "/pins", nil))
	require.Contains(t, w.Body.String(), `"pinned":["02aa"]`)
}
