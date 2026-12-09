package visor

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// skychatTestRemote is a fake remote visor's dmsg HTTP port. Requests reach
// handler with RemoteAddr set to the hypervisor's key, as a dmsg stream has.
func skychatTestRemote(t *testing.T, hvPK cipher.PubKey, handler http.HandlerFunc) http.RoundTripper {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = hvPK.Hex() + ":49152"
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
		DisableCompression: true,
	}
}

func skychatTestHypervisor(local, remote cipher.PubKey, transport http.RoundTripper) http.Handler {
	hv := &Hypervisor{
		c:                      visorconfig.HypervisorConfig{PK: local},
		visor:                  &Visor{opts: Options{NoCSRF: true}},
		mu:                     new(sync.RWMutex),
		remoteVisors:           map[cipher.PubKey]Conn{remote: {}},
		skychatRemoteTransport: transport,
	}
	r := httputil.NewRouter()
	r.HandleFunc("/visors/{pk}/skychat/proxy/{rest...}", hv.skychatProxyHandler())
	return r
}

func skychatTestError(t *testing.T, rr *httptest.ResponseRecorder) string {
	var body struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	return body.Error
}

// The Chat tab of a remote visor shows that visor's chat, never the local one.
func TestSkychatProxyLocalVsRemote(t *testing.T) {
	local, _ := cipher.GenerateKeyPair()
	remote, _ := cipher.GenerateKeyPair()
	stranger, _ := cipher.GenerateKeyPair()

	skychat := http.NewServeMux()
	skychat.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("local-chat")) //nolint:errcheck
	})
	launcher.RegisterHTTPHandler(skyenv.SkychatName, skychat)
	defer launcher.ClearHTTPHandler(skyenv.SkychatName, skychat)

	var gotPath, gotCookie, gotType string
	transport := skychatTestRemote(t, local, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotCookie, gotType = r.URL.RequestURI(), r.Header.Get("Cookie"), r.Header.Get("Content-Type")
		w.Header().Set(skychatHypervisorHeader, "1")
		_, _ = w.Write([]byte("remote-chat")) //nolint:errcheck
	})
	r := skychatTestHypervisor(local, remote, transport)

	get := func(pk cipher.PubKey) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/visors/"+pk.Hex()+"/skychat/proxy/messages?peer=x", strings.NewReader("{}"))
		req.Header.Set("Cookie", "swm-session=secret")
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rr, req)
		return rr
	}

	rr := get(local)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, "local-chat", rr.Body.String())

	rr = get(remote)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, "remote-chat", rr.Body.String())
	require.Equal(t, "/skychat/messages?peer=x", gotPath)
	require.Empty(t, gotCookie, "the hypervisor session cookie must not reach the remote visor")
	require.Equal(t, "application/json", gotType)
	require.Empty(t, rr.Header().Get(skychatHypervisorHeader))

	rr = get(stranger)
	require.Equal(t, http.StatusNotFound, rr.Code)
	require.NotContains(t, rr.Body.String(), "local-chat")
	require.Contains(t, skychatTestError(t, rr), "connected")
}

// A remote visor that predates the route answers without the marker header,
// and the UI gets an error that says to update it.
func TestSkychatProxyRemoteOld(t *testing.T) {
	local, _ := cipher.GenerateKeyPair()
	remote, _ := cipher.GenerateKeyPair()
	transport := skychatTestRemote(t, local, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html>log server landing page</html>")) //nolint:errcheck
	})
	r := skychatTestHypervisor(local, remote, transport)

	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/visors/"+remote.Hex()+"/skychat/proxy/messages", nil))
	require.Equal(t, http.StatusNotImplemented, rr.Code)
	require.Contains(t, skychatTestError(t, rr), "update it")
}

// A remote visor's SSE events reach the browser while the stream is open.
func TestSkychatProxyRemoteStream(t *testing.T) {
	local, _ := cipher.GenerateKeyPair()
	remote, _ := cipher.GenerateKeyPair()
	streamEnded := make(chan struct{})
	transport := skychatTestRemote(t, local, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(skychatHypervisorHeader, "1")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: one\n\n")) //nolint:errcheck
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(streamEnded)
	})
	hvSrv := httptest.NewServer(skychatTestHypervisor(local, remote, transport))
	defer hvSrv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hvSrv.URL+"/visors/"+remote.Hex()+"/skychat/proxy/sse", nil)
	require.NoError(t, err)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))

	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "data: one\n", line)

	cancel()
	select {
	case <-streamEnded:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the browser stream did not close the remote stream")
	}
}

// The ui2 chat tab of a remote visor reads that visor's skychat, and says to
// update a visor too old to serve it.
func TestUI2ChatRemote(t *testing.T) {
	local, _ := cipher.GenerateKeyPair()
	remote, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()

	serve := func(old bool) string {
		transport := skychatTestRemote(t, local, func(w http.ResponseWriter, r *http.Request) {
			if old {
				_, _ = w.Write([]byte("<html>log server landing page</html>")) //nolint:errcheck
				return
			}
			w.Header().Set(skychatHypervisorHeader, "1")
			if r.URL.Path == "/skychat/history" {
				_, _ = w.Write([]byte(`[{"peer":"` + peer.Hex() + `","message":"hi","timestamp":"2026-12-01T00:00:00Z"}]`)) //nolint:errcheck
				return
			}
			_, _ = w.Write([]byte(`{}`)) //nolint:errcheck
		})
		hv := &Hypervisor{
			c:                      visorconfig.HypervisorConfig{PK: local},
			visor:                  &Visor{conf: &visorconfig.V1{Common: &visorconfig.Common{}}, opts: Options{NoCSRF: true}},
			mu:                     new(sync.RWMutex),
			remoteVisors:           map[cipher.PubKey]Conn{remote: {API: &ui2FakeAPI{}}},
			skychatRemoteTransport: transport,
		}
		r := httputil.NewRouter()
		hv.ui2Routes(r)
		srv := httptest.NewServer(r)
		t.Cleanup(srv.Close)
		_, body := ui2Do(t, ui2Req(t, http.MethodGet, srv.URL+"/visors/"+remote.Hex()+"/chat", "", ""))
		return body
	}

	body := serve(false)
	require.Contains(t, body, `id="chat-list"`)
	require.Contains(t, body, peer.Hex())

	body = serve(true)
	require.NotContains(t, body, `id="chat-list"`)
	require.Contains(t, body, "update it")
}

// A visor serves its skychat only to its configured hypervisors, and always
// marks the answer so a hypervisor can tell it from an older visor.
func TestSkychatHypervisorServe(t *testing.T) {
	hvPK, _ := cipher.GenerateKeyPair()
	stranger, _ := cipher.GenerateKeyPair()

	var gotToken, gotPath string
	skychat := http.NewServeMux()
	skychat.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		gotToken, gotPath = r.Header.Get("X-Skychat-Internal-Token"), r.URL.Path
		_, _ = w.Write([]byte("chat")) //nolint:errcheck
	})
	launcher.RegisterHTTPHandler(skyenv.SkychatName, skychat)
	defer launcher.ClearHTTPHandler(skyenv.SkychatName, skychat)

	v := &Visor{conf: &visorconfig.V1{Launcher: &visorconfig.Launcher{}}}
	v.conf.Hypervisors = []cipher.PubKey{hvPK}
	mux := http.NewServeMux()
	mux.HandleFunc(skychatHypervisorPath, v.skychatHypervisorServe)

	serve := func(remoteAddr string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/skychat/history/peers", nil)
		req.RemoteAddr = remoteAddr
		mux.ServeHTTP(rr, req)
		return rr
	}

	rr := serve(hvPK.Hex() + ":49152")
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, "chat", rr.Body.String())
	require.Equal(t, "/history/peers", gotPath)
	require.NotEmpty(t, gotToken)
	require.Equal(t, "1", rr.Header().Get(skychatHypervisorHeader))

	for _, addr := range []string{stranger.Hex() + ":49152", "127.0.0.1:49152", ""} {
		rr = serve(addr)
		require.Equal(t, http.StatusForbidden, rr.Code, addr)
		require.Equal(t, "1", rr.Header().Get(skychatHypervisorHeader), addr)
		require.NotEqual(t, "chat", rr.Body.String(), addr)
	}
}

// The skychat proxy carries a long-lived SSE stream, so the hypervisor must
// not serve it under the /api deadline, which cut the stream every 30 s.
func TestSkychatProxyHasNoAPIDeadline(t *testing.T) {
	local, _ := cipher.GenerateKeyPair()
	remote, _ := cipher.GenerateKeyPair()
	inner := skychatTestRemote(t, local, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(skychatHypervisorHeader, "1")
		_, _ = w.Write([]byte("ok")) //nolint:errcheck
	})
	deadlines := make(chan bool, 1)
	transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		_, set := req.Context().Deadline()
		deadlines <- set
		return inner.RoundTrip(req)
	})
	common := &visorconfig.Common{PK: local}
	common.SetLogger(logging.NewMasterLogger())
	hv := &Hypervisor{
		c:                      visorconfig.HypervisorConfig{PK: local},
		visor:                  &Visor{conf: &visorconfig.V1{Common: common}, opts: Options{NoCSRF: true}},
		logger:                 logging.MustGetLogger("test"),
		mu:                     new(sync.RWMutex),
		remoteVisors:           map[cipher.PubKey]Conn{remote: {}},
		skychatRemoteTransport: transport,
	}
	rr := httptest.NewRecorder()
	hv.makeMux().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/visors/"+remote.Hex()+"/skychat/proxy/messages", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.False(t, <-deadlines, "the skychat proxy request carries the /api deadline")
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
