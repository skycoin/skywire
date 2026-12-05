package visor

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skynet"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

const modelKeyTestKey = "sk-test-0123456789"

// lockedBuffer collects log lines written from several goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func modelKeyFileWrite(t *testing.T, mode os.FileMode, key string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "model.key")
	require.NoError(t, os.WriteFile(p, []byte(key+"\n"), mode))
	require.NoError(t, os.Chmod(p, mode))
	return p
}

func TestModelKeyRead(t *testing.T) {
	key, err := modelKeyRead(modelKeyFileWrite(t, 0o600, modelKeyTestKey))
	require.NoError(t, err)
	require.Equal(t, modelKeyTestKey, key)

	if runtime.GOOS != "windows" {
		_, err = modelKeyRead(modelKeyFileWrite(t, 0o644, modelKeyTestKey))
		require.ErrorContains(t, err, "readable by other users")
		require.NotContains(t, err.Error(), modelKeyTestKey)
	}

	_, err = modelKeyRead(modelKeyFileWrite(t, 0o600, " "))
	require.ErrorContains(t, err, "empty")

	_, err = modelKeyRead(filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)
}

// A model key entry open to every peer is refused.
func TestModelKeyNeedsWhitelist(t *testing.T) {
	fps := NewForwardedPorts("")
	require.ErrorIs(t, fps.Register(visorapi.ForwardedPort{Port: 18560, ModelKeyFile: "/k"}), errModelKeyNoWhitelist)
	pk, _ := cipher.GenerateKeyPair()
	require.NoError(t, fps.Register(visorapi.ForwardedPort{Port: 18560, ModelKeyFile: "/k", Whitelist: []cipher.PubKey{pk}}))
}

// modelKeyUpstreamFake stands in for the provider. It checks what the
// service sends and streams two events, the second after the returned
// release is called, which cleanup also does.
func modelKeyUpstreamFake(t *testing.T) (upstream string, release func()) {
	t.Helper()
	ch := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(ch) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Method != http.MethodPost ||
			r.Header.Get("X-Api-Key") != modelKeyTestKey || r.Header.Get("Authorization") != "" ||
			r.Header.Get("X-Skywire-Remote-PK") != "" || r.Header.Get("Anthropic-Version") == "" {
			http.Error(w, "bad request headers", http.StatusTeapot)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body) //nolint:errcheck
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: one\n\n") //nolint:errcheck
		w.(http.Flusher).Flush()
		<-ch
		_, _ = io.WriteString(w, "event: two\n\n") //nolint:errcheck
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(release)
	return srv.URL, release
}

// TestModelKeyOverSkynet calls the service the way a browser desk does when
// it dials <pk>.dmsg:<port> and the dial is carried over skynet.
func TestModelKeyOverSkynet(t *testing.T) {
	upstream, release := modelKeyUpstreamFake(t)

	const port = 18560
	clientPK, _ := cipher.GenerateKeyPair()
	otherPK, _ := cipher.GenerateKeyPair()
	serverPK, _ := cipher.GenerateKeyPair()
	logs := &lockedBuffer{}
	mlog := logging.NewMasterLogger()
	mlog.SetOutput(logs)
	v := &Visor{
		log:              mlog.PackageLogger("visor"),
		modelKeyUpstream: upstream,
		services:         NewServiceRegistry(),
		forwardedPorts:   NewForwardedPorts(""),
		allowed:          allowedPortsState{ports: map[int]bool{}, mu: new(sync.RWMutex)},
	}
	require.NoError(t, v.RegisterForwardedPort(visorapi.ForwardedPort{
		Port: port, Skynet: true, Whitelist: []cipher.PubKey{clientPK},
		ModelKeyFile: modelKeyFileWrite(t, 0o600, modelKeyTestKey),
	}))

	base := skynetForwardTestClient(t, v, mlog.PackageLogger("skyfwd"), serverPK, clientPK, port)

	req, err := http.NewRequest(http.MethodPost, base+"/v1/messages", strings.NewReader(`{"model":"m","stream":true}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer caller-sent-this")
	req.Header.Set("X-Skywire-Remote-PK", otherPK.Hex())
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, http.StatusOK, resp.StatusCode)
	r := bufio.NewReader(resp.Body)
	line, err := r.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "event: one\n", line, "the first event arrives before the reply ends")
	release()
	rest, err := io.ReadAll(r)
	require.NoError(t, err)
	require.Contains(t, string(rest), "event: two")

	resp, err = http.Get(base + "/v1/models") //nolint:noctx
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusNotFound, resp.StatusCode)

	// Read only inside a request, so restoring it once the test ends is safe.
	limit := modelKeyBodyLimit
	modelKeyBodyLimit = 16
	t.Cleanup(func() { modelKeyBodyLimit = limit })
	resp, err = http.Post(base+"/v1/messages", "application/json", strings.NewReader(strings.Repeat("x", 64))) //nolint:noctx
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)

	require.Eventually(t, func() bool { return strings.Contains(logs.String(), "status=404") }, 5*time.Second, 10*time.Millisecond)
	out := logs.String()
	require.Contains(t, out, `caller="`+clientPK.Hex()+`"`)
	require.Contains(t, out, "status=200")
	require.NotContains(t, out, modelKeyTestKey)
	require.NotContains(t, out, "caller-sent-this")
}

// dmsgPeerConn reports a dmsg caller address, as a dmsg stream does.
type dmsgPeerConn struct {
	net.Conn
	pk cipher.PubKey
}

func (c dmsgPeerConn) RemoteAddr() net.Addr { return dmsg.Addr{PK: c.pk, Port: 1} }

// TestModelKeyOverDmsg calls the service over the dmsg forwarder path, and
// checks that a caller outside the whitelist is turned away.
func TestModelKeyOverDmsg(t *testing.T) {
	upstream, release := modelKeyUpstreamFake(t)
	release()
	clientPK, _ := cipher.GenerateKeyPair()
	otherPK, _ := cipher.GenerateKeyPair()
	v := &Visor{
		log:              logging.MustGetLogger("visor"),
		modelKeyUpstream: upstream,
		forwardedPorts:   NewForwardedPorts(""),
		allowed:          allowedPortsState{ports: map[int]bool{}, mu: new(sync.RWMutex)},
	}
	const port = 18562
	require.NoError(t, v.forwardedPorts.Register(visorapi.ForwardedPort{
		Port: port, DMSG: true, Whitelist: []cipher.PubKey{clientPK},
		ModelKeyFile: modelKeyFileWrite(t, 0o600, modelKeyTestKey),
	}))
	call := func(pk cipher.PubKey) (*http.Response, error) {
		tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			server, client := net.Pipe()
			go v.serveForwardConn(dmsgPeerConn{Conn: server, pk: pk}, port, port, "dmsg", v.log) //nolint:gosec // a test conn, no request context
			return client, nil
		}}
		defer tr.CloseIdleConnections()
		return (&http.Client{Transport: tr, Timeout: 5 * time.Second}).Post("http://peer/v1/messages", "application/json", strings.NewReader(`{}`)) //nolint:noctx
	}
	resp, err := call(clientPK)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.Contains(t, string(body), "event: two")

	_, err = call(otherPK)
	require.Error(t, err, "a caller outside the whitelist gets no reply")
}

// TestInjectPKOverSkynet checks that a .dmsg dial carried over skynet gets
// the caller key header, as the dmsg path does.
func TestInjectPKOverSkynet(t *testing.T) {
	seen := make(chan string, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("X-Skywire-Remote-PK")
	}))
	defer backend.Close()

	const port = 18561
	clientPK, _ := cipher.GenerateKeyPair()
	serverPK, _ := cipher.GenerateKeyPair()
	v := &Visor{
		log:            logging.MustGetLogger("visor"),
		services:       NewServiceRegistry(),
		forwardedPorts: NewForwardedPorts(""),
		allowed:        allowedPortsState{ports: map[int]bool{}, mu: new(sync.RWMutex)},
	}
	require.NoError(t, v.RegisterForwardedPort(visorapi.ForwardedPort{
		Port: port, Skynet: true, InjectPK: true, ProxyAddr: strings.TrimPrefix(backend.URL, "http://"),
	}))
	base := skynetForwardTestClient(t, v, logging.MustGetLogger("skyfwd"), serverPK, clientPK, port)

	req, err := http.NewRequest(http.MethodGet, base+"/", nil)
	require.NoError(t, err)
	req.Header.Set("X-Skywire-Remote-PK", "forged")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, clientPK.Hex(), <-seen)
}

// skynetForwardTestClient forwards a local port to port on v as clientPK
// does over a skynet route, and returns its base URL.
func skynetForwardTestClient(t *testing.T, v *Visor, log *logging.Logger, serverPK, clientPK cipher.PubKey, port int) string {
	t.Helper()
	dialRemote := func() (net.Conn, error) {
		serverEnd, clientEnd := net.Pipe()
		go handleServerConn(log, &pkPipeConn{Conn: serverEnd, pk: clientPK}, v)
		return clientEnd, nil
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	localPort := probe.Addr().(*net.TCPAddr).Port
	require.NoError(t, probe.Close())
	client := skynet.NewClient(logging.MustGetLogger("skynet_client_test"), serverPK, port, localPort, dialRemote)
	go client.Serve()                        //nolint:errcheck
	t.Cleanup(func() { _ = client.Close() }) //nolint:errcheck
	base := fmt.Sprintf("http://127.0.0.1:%d", localPort)
	require.Eventually(t, func() bool {
		c, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
		if err == nil {
			_ = c.Close() //nolint:errcheck
		}
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	return base
}
