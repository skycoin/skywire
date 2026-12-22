package visor

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/accesslog"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/logstore"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// forwardAccessVisor is a visor that logs at the default level, and a wait for
// the next n lines about peer in its runtime log, whichever module wrote them.
func forwardAccessVisor(t *testing.T) (*Visor, func(peer cipher.PubKey, n int) []map[string]any) {
	t.Helper()
	master := logging.NewMasterLogger()
	master.SetOutput(io.Discard)
	master.SetLevel(logging.InfoLevel)
	store, hook := logstore.MakeStore(300)
	master.AddHook(hook)
	v := forwardTestVisor(t)
	v.log = master.PackageLogger("visor")
	v.forwardAccess = accesslog.New(master.PackageLogger(accesslog.Module))
	return v, func(peer cipher.PubKey, n int) []map[string]any {
		t.Helper()
		var out []map[string]any
		require.Eventually(t, func() bool {
			out = nil
			raw, _, _ := store.GetLogsSince(0)
			for _, r := range raw {
				if strings.Contains(r, peer.Hex()) {
					var m map[string]any
					require.NoError(t, json.Unmarshal([]byte(r), &m))
					out = append(out, m)
				}
			}
			return len(out) >= n
		}, 5*time.Second, 10*time.Millisecond)
		require.Len(t, out, n)
		return out
	}
}

// visitForward runs one visitor's connection over dmsg or skynet.
func visitForward(t *testing.T, v *Visor, port int, transport string, pk cipher.PubKey) net.Conn {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() }) //nolint:errcheck
	require.NoError(t, client.SetDeadline(time.Now().Add(5*time.Second)))
	if transport == "dmsg" {
		go v.serveForwardConn(dmsgPeerConn{Conn: server, pk: pk}, port, "dmsg", v.log)
		return client
	}
	go handleServerConn(v.log, &muxPeerConn{Conn: &pkAddrConn{Conn: server, remote: skynetPeerAddr(pk)}, pk: pk}, v)
	_, err := io.ReadFull(client, make([]byte, 1))
	require.NoError(t, err)
	msg, err := json.Marshal(clientMsg{Port: port})
	require.NoError(t, err)
	_, err = client.Write(msg)
	require.NoError(t, err)
	_, err = client.Read(make([]byte, 1024))
	require.NoError(t, err)
	return client
}

func TestForwardAccessConnection(t *testing.T) {
	for _, transport := range []string{"dmsg", "skynet"} {
		t.Run(transport, func(t *testing.T) {
			v, lines := forwardAccessVisor(t)
			pk, _ := cipher.GenerateKeyPair()
			require.NoError(t, v.RegisterForwardedPort(visorapi.ForwardedPort{Port: 18090, LocalPort: forwardEchoService(t), Skynet: true}))
			c := visitForward(t, v, 18090, transport, pk)
			_, err := c.Write([]byte("ping"))
			require.NoError(t, err)
			_, err = io.ReadFull(c, make([]byte, 4))
			require.NoError(t, err)
			require.NoError(t, c.Close())

			line := lines(pk, 1)[0]
			require.Equal(t, "forward_access", line["_module"])
			require.Equal(t, "connection", line["msg"])
			require.InDelta(t, 18090, line["port"], 0)
			require.Equal(t, transport, line["transport"])
			require.InDelta(t, 4, line["bytes_in"], 0)
			require.InDelta(t, 4, line["bytes_out"], 0)
			require.NotEmpty(t, line["duration"])
		})
	}
}

// A refused visitor gets one line, in the access log, on either transport.
func TestForwardAccessRefused(t *testing.T) {
	for _, transport := range []string{"dmsg", "skynet"} {
		t.Run(transport, func(t *testing.T) {
			v, lines := forwardAccessVisor(t)
			friend, _ := cipher.GenerateKeyPair()
			pk, _ := cipher.GenerateKeyPair()
			require.NoError(t, v.RegisterForwardedPort(visorapi.ForwardedPort{
				Port: 18091, LocalPort: forwardEchoService(t), Skynet: true, Whitelist: []cipher.PubKey{friend},
			}))
			c := visitForward(t, v, 18091, transport, pk)
			_, err := c.Read(make([]byte, 1))
			if transport == "dmsg" {
				require.Error(t, err)
			}
			line := lines(pk, 1)[0]
			require.Equal(t, "forward_access", line["_module"])
			require.Equal(t, "warning", line["level"])
			require.InDelta(t, 18091, line["port"], 0)
		})
	}
}

func TestForwardAccessInjectPK(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "hello") //nolint:errcheck
	}))
	defer backend.Close()
	for _, transport := range []string{"dmsg", "skynet"} {
		t.Run(transport, func(t *testing.T) {
			v, lines := forwardAccessVisor(t)
			pk, _ := cipher.GenerateKeyPair()
			require.NoError(t, v.RegisterForwardedPort(visorapi.ForwardedPort{
				Port: 18092, Skynet: true, InjectPK: true, ProxyAddr: strings.TrimPrefix(backend.URL, "http://"),
			}))
			c := visitForward(t, v, 18092, transport, pk)
			_, err := io.WriteString(c, "GET /a?b=secret HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
			require.NoError(t, err)
			_, err = io.ReadAll(c)
			require.NoError(t, err)

			line := lines(pk, 1)[0]
			require.Equal(t, "request", line["msg"])
			require.Equal(t, "/a", line["path"])
			require.Equal(t, transport, line["transport"])
			require.InDelta(t, http.StatusOK, line["status"], 0)
			require.InDelta(t, len("hello"), line["bytes"], 0)
		})
	}
}

// The transport of a request for a site on port 80 comes from its connection.
func TestForwardAccessSiteTransport(t *testing.T) {
	v, lines := forwardAccessVisor(t)
	api := logserver.New(v.log, t.TempDir(), "", nil, nil, &visorconfig.Survey{}, nil)
	api.SetAccessLog(v.forwardAccess)
	api.SetVhosts([]logserver.Vhost{{Name: "blog", Names: []string{"blog"}, Handler: http.NotFoundHandler()}})
	get := func(client net.Conn) {
		require.NoError(t, client.SetDeadline(time.Now().Add(5*time.Second)))
		_, err := io.WriteString(client, "GET / HTTP/1.1\r\nHost: blog\r\nConnection: close\r\n\r\n")
		require.NoError(t, err)
		_, err = io.ReadAll(client)
		require.NoError(t, err)
	}
	v.services.Register(80, "log_server", HTTPHandler(api, v.log))
	own, _ := cipher.GenerateKeyPair()
	c, err := v.services.SelfDialAs(80, own)
	require.NoError(t, err)
	get(c)
	require.Equal(t, "self", lines(own, 1)[0]["transport"])

	bySkynet, _ := cipher.GenerateKeyPair()
	get(visitForward(t, v, 80, "skynet", bySkynet))
	require.Equal(t, "skynet", lines(bySkynet, 1)[0]["transport"])

	byDmsg, _ := cipher.GenerateKeyPair()
	client, server := net.Pipe()
	srv := &http.Server{Handler: api, ConnContext: connTransportContext, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(newSingleConnListener(dmsgPeerConn{Conn: server, pk: byDmsg})) //nolint:errcheck
	defer srv.Close()                                                           //nolint:errcheck
	get(client)
	require.Equal(t, "dmsg", lines(byDmsg, 1)[0]["transport"])
}
