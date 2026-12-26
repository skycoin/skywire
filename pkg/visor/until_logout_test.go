// Package visor pkg/visor/until_logout_test.go c3-vis-core
package visor

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/usermanager"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// An open terminal must end with the login that opened it, and only with that one.
func TestUntilLogout(t *testing.T) {
	store, err := usermanager.NewBoltUserStore(t.TempDir() + "/users.db")
	require.NoError(t, err)
	cookies := visorconfig.CookieConfig{HashKey: make([]byte, 32), BlockKey: make([]byte, 32), Path: "/"}
	cookies.FillDefaults()
	users := usermanager.NewUserManager(logging.NewMasterLogger(), store, cookies)
	defer users.Close() //nolint:errcheck
	const password = "Str0ng-Passw0rd!"
	require.NoError(t, users.SetAdminPassword(password))

	login := func() *http.Cookie {
		rec := httptest.NewRecorder()
		users.Login()(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"username":"admin","password":"`+password+`"}`)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Result().Cookies()[0]
	}
	request := func(cookie *http.Cookie) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(cookie)
		return r
	}
	open := func(cookie *http.Cookie) (ended chan struct{}) {
		opened := make(chan struct{})
		ended = make(chan struct{})
		terminal := untilLogout(func(_ http.ResponseWriter, r *http.Request) {
			close(opened)
			<-r.Context().Done()
			close(ended)
		})
		go users.Authorize(terminal).ServeHTTP(httptest.NewRecorder(), request(cookie))
		<-opened
		return ended
	}

	first, second := login(), login()
	ofFirst, ofSecond := open(first), open(second)
	users.Logout()(httptest.NewRecorder(), request(first))
	select {
	case <-ofFirst:
	case <-time.After(5 * time.Second):
		t.Fatal("the terminal outlived the logout")
	}
	select {
	case <-ofSecond:
		t.Fatal("another login's terminal was closed")
	case <-time.After(50 * time.Millisecond):
	}
	require.NoError(t, users.SetAdminPassword(password+"2"))
	select {
	case <-ofSecond:
	case <-time.After(5 * time.Second):
		t.Fatal("the terminal outlived the password change")
	}
}
