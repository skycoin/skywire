//go:build !mobile

package visor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// updaterStub is a hostUpdater whose Install starts the download.
type updaterStub struct {
	state ui2.Update
	err   error
}

func (u *updaterStub) Check(context.Context) ui2.Update { return u.state }

func (u *updaterStub) Install() error {
	u.state.Downloading = u.err == nil
	return u.err
}

func TestUI2Update(t *testing.T) {
	hv := newUI2Hypervisor(t)
	pk := hv.c.PK
	router := httputil.NewRouter()
	hv.ui2Routes(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	page := srv.URL + "/visors/" + pk.Hex() + "/info"
	get := func(path string) (*http.Response, string) {
		req := ui2Req(t, http.MethodGet, page+path, "", "")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		resp := rec.Result()
		require.NoError(t, resp.Body.Close())
		return resp, rec.Body.String()
	}

	_, body := get("")
	require.NotContains(t, body, "info-update", "no updater, no box")
	resp, _ := get("/update")
	require.Equal(t, http.StatusNotFound, resp.StatusCode)

	stub := &updaterStub{}
	hv.updater = stub
	_, body = get("")
	require.Contains(t, body, `id="info-update"`)
	_, body = get("/update")
	require.NotContains(t, body, "<button")

	stub.state.Version = "v1.3.138"
	_, body = get("/update")
	require.Contains(t, body, "Skywire v1.3.138 is available.")
	require.Contains(t, body, `hx-post="visors/`+pk.Hex()+`/info/update"`)

	stub.state.NoticeOnly = true
	_, body = get("/update")
	require.Contains(t, body, "Skywire v1.3.138 is available.")
	require.Contains(t, body, `href="https://github.com/skycoin/skywire/releases/tag/v1.3.138"`)
	require.NotContains(t, body, "<button")
	stub.state.NoticeOnly = false

	stub.err = errors.New("no space left")
	_, body = ui2Do(t, ui2Req(t, http.MethodPost, page+"/update", "", ""))
	require.Contains(t, body, "no space left")

	stub.err, stub.state.Percent = nil, 42
	_, body = ui2Do(t, ui2Req(t, http.MethodPost, page+"/update", "", ""))
	require.Contains(t, body, "42%")
	require.Contains(t, body, `hx-trigger="every 2s"`)
	require.NotContains(t, body, "<button")

	resp, _ = get("/update?started=1")
	require.Empty(t, resp.Header.Get("HX-Refresh"), "still running")
	stub.state = ui2.Update{}
	resp, _ = get("/update?started=1")
	require.Equal(t, "true", resp.Header.Get("HX-Refresh"), "the new version answered")

	other, _ := cipher.GenerateKeyPair()
	hv.c.PK = other
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetPathValue("pk", pk.Hex())
	require.Nil(t, hv.updaterFor(r), "another visor cannot be updated from here")
}
