package visor

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// TestPingSizeRefused checks that a ping over the limit is refused before any
// of it is read.
func TestPingSizeRefused(t *testing.T) {
	here, peer := net.Pipe()
	go handlePingConn(logging.MustGetLogger("test"), here, nil)
	require.NoError(t, peer.SetDeadline(time.Now().Add(5*time.Second)))
	_, err := peer.Write([]byte(`{"size":16777217}`))
	require.NoError(t, err)
	_, err = peer.Read(make([]byte, 2))
	require.ErrorIs(t, err, io.EOF)
}

// TestPingSizeAccepted checks that an ordinary ping is still answered.
func TestPingSizeAccepted(t *testing.T) {
	here, peer := net.Pipe()
	defer peer.Close() //nolint:errcheck
	go handlePingConn(logging.MustGetLogger("test"), here, nil)
	require.NoError(t, peer.SetDeadline(time.Now().Add(5*time.Second)))
	_, err := peer.Write([]byte(`{"size":4}`))
	require.NoError(t, err)
	ack := make([]byte, 2)
	_, err = io.ReadFull(peer, ack)
	require.NoError(t, err)
	require.Equal(t, "ok", string(ack))
}

// TestCSRFGuardRefusesOtherSites checks the guard the browse stream now has.
func TestCSRFGuardRefusesOtherSites(t *testing.T) {
	hv := &Hypervisor{}
	h := hv.csrfGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	for site, want := range map[string]int{"cross-site": http.StatusForbidden, "same-origin": http.StatusOK} {
		r := httptest.NewRequest(http.MethodPost, "/api/browse-stream/", strings.NewReader("{}"))
		r.Header.Set("Sec-Fetch-Site", site)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		require.Equal(t, want, rec.Code, site)
	}
}
