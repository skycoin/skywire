//go:build !mobile

package visor

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/a-h/templ"
	"github.com/stretchr/testify/require"
)

func TestUI2RenderPolledUnchanged(t *testing.T) {
	hv := &Hypervisor{}
	page := templ.Raw(`<div id="chat-log">hello</div>`)
	w := httptest.NewRecorder()
	hv.renderPolled(w, httptest.NewRequest(http.MethodGet, "/visors/x/chat/log", nil), page)
	require.Equal(t, http.StatusOK, w.Code)
	sum := w.Header().Get(ui2PollHashHeader)
	require.NotEmpty(t, sum)
	require.Contains(t, w.Body.String(), "hello")

	r := httptest.NewRequest(http.MethodGet, "/visors/x/chat/log", nil)
	r.Header.Set(ui2PollHashHeader, sum)
	w = httptest.NewRecorder()
	hv.renderPolled(w, r, page)
	require.Equal(t, http.StatusNoContent, w.Code, "an unchanged log is not sent again")
	require.Empty(t, w.Body.String())

	w = httptest.NewRecorder()
	hv.renderPolled(w, r, templ.Raw(`<div id="chat-log">hello again</div>`))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotEqual(t, sum, w.Header().Get(ui2PollHashHeader))
}
