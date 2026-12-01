//go:build !mobile

package visor

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/a-h/templ"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

func TestUI2ChatUnreadOnce(t *testing.T) {
	var s ui2ChatState
	ms := []ui2.ChatMsg{
		{ID: "1", TS: time.Now()},
		{ID: "2", TS: time.Now(), Outgoing: true},
		{ID: "3", TS: time.Now().Add(-30 * 24 * time.Hour)},
		{TS: time.Now()},
	}
	require.Equal(t, []string{"1"}, s.unread(ms))
	require.Empty(t, s.unread(ms), "a receipt goes out once")
}

func TestUI2ChatDataURI(t *testing.T) {
	mime, b, ok := ui2ChatDataURI("data:image/png;base64,aGk=")
	require.True(t, ok)
	require.Equal(t, "image/png", mime)
	require.Equal(t, "hi", string(b))
	_, _, ok = ui2ChatDataURI("data:text/html;base64,aGk=")
	require.False(t, ok)
	_, _, ok = ui2ChatDataURI("")
	require.False(t, ok)
}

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

func TestUI2ChatJoinArgs(t *testing.T) {
	require.Equal(t, "skychat:invite:abc", ui2ChatJoinArgs(" skychat:invite:abc ").Invite)
	a := ui2ChatJoinArgs("skychat://0123/room")
	require.Empty(t, a.Invite)
	require.Equal(t, "skychat://0123/room", a.Address)
}
