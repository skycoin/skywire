package visor

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// forwardEchoService answers every connection with what it sends.
func forwardEchoService(t *testing.T) int {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lis.Close() }) //nolint:errcheck
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			go func() {
				_, _ = io.Copy(c, c) //nolint:errcheck
				_ = c.Close()        //nolint:errcheck
			}()
		}
	}()
	return lis.Addr().(*net.TCPAddr).Port
}

func forwardTestVisor(t *testing.T) *Visor {
	t.Helper()
	conf, _ := newTestConfig(t)
	v := &Visor{
		conf:             conf,
		log:              logging.MustGetLogger("forward_scope_test"),
		forwardedPorts:   NewForwardedPorts(filepath.Join(t.TempDir(), "forwarded_ports.json")),
		services:         NewServiceRegistry(),
		dmsgFwdListeners: make(map[int]context.CancelFunc),
	}
	v.allowed = allowedPortsState{ports: make(map[int]bool), mu: new(sync.RWMutex)}
	return v
}

// echoes reports whether a dmsg caller of port gets its bytes back.
func echoes(t *testing.T, from *dmsg.Client, to cipher.PubKey, port uint16) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := from.DialStream(dmsg.WithoutDialFailBackoff(ctx), dmsg.Addr{PK: to, Port: port})
	if err != nil {
		return false
	}
	defer c.Close() //nolint:errcheck
	if _, err := c.Write([]byte("ping")); err != nil {
		return false
	}
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return false
	}
	buf := make([]byte, 4)
	_, err = io.ReadFull(c, buf)
	return err == nil && string(buf) == "ping"
}

// A forward answers over dmsg only while its entry says so, and a removed one
// must not stay open without its whitelist.
func TestForwardFollowsItsDmsgSetting(t *testing.T) {
	env := dmsgtest.NewEnv(t, 10*time.Second)
	require.NoError(t, env.Startup(0, 1, 0, nil))
	t.Cleanup(env.Shutdown)
	host, err := env.NewClient(nil)
	require.NoError(t, err)
	caller, err := env.NewClient(nil)
	require.NoError(t, err)

	v := forwardTestVisor(t)
	v.dmsgC = host
	const port = 18080
	fp := visorapi.ForwardedPort{Port: port, LocalPort: forwardEchoService(t), DMSG: true, Skynet: true}
	reached := func() bool { return echoes(t, caller, host.LocalPK(), port) }

	require.NoError(t, v.RegisterForwardedPort(fp))
	require.True(t, reached())

	fp.DMSG = false
	require.NoError(t, v.UpdateForwardedPort(fp))
	require.False(t, reached(), "dmsg switched off")

	fp.DMSG = true
	require.NoError(t, v.UpdateForwardedPort(fp))
	require.True(t, reached(), "dmsg switched back on")

	fp.LocalPort = forwardEchoService(t)
	require.NoError(t, v.UpdateForwardedPort(fp))
	require.True(t, reached(), "a new local port applies")

	other, _ := cipher.GenerateKeyPair()
	fp.Whitelist = []cipher.PubKey{other}
	require.NoError(t, v.UpdateForwardedPort(fp))
	require.False(t, reached(), "caller is not whitelisted")

	require.NoError(t, v.DeregisterTCPPort(port))
	require.False(t, reached(), "forward removed")

	fp.Whitelist = nil
	require.NoError(t, v.RegisterForwardedPort(fp))
	fp.DMSG = false
	require.NoError(t, v.RegisterForwardedPort(fp))
	require.False(t, reached(), "registered again without dmsg")
}

// forwardingAsk runs the client side of the sky-forwarding handshake and
// returns the server's error.
func forwardingAsk(t *testing.T, v *Visor, port int) (net.Conn, *string) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() }) //nolint:errcheck
	pk, _ := cipher.GenerateKeyPair()
	go handleServerConn(v.log, &muxPeerConn{Conn: server, pk: pk}, v)
	require.NoError(t, client.SetDeadline(time.Now().Add(5*time.Second)))
	_, err := io.ReadFull(client, make([]byte, 1))
	require.NoError(t, err)
	msg, err := json.Marshal(clientMsg{Port: port})
	require.NoError(t, err)
	_, err = client.Write(msg)
	require.NoError(t, err)
	buf := make([]byte, 1024)
	n, err := client.Read(buf)
	require.NoError(t, err)
	var reply serverReply
	require.NoError(t, json.Unmarshal(buf[:n], &reply))
	return client, reply.Error
}

// The skynet side of a forward uses the entry's local port, as dmsg does.
func TestSkynetForwardUsesLocalPort(t *testing.T) {
	v := forwardTestVisor(t)
	fp := visorapi.ForwardedPort{Port: 18081, LocalPort: forwardEchoService(t), Skynet: true}
	require.NoError(t, v.RegisterForwardedPort(fp))

	c, refused := forwardingAsk(t, v, fp.Port)
	require.Nil(t, refused)
	_, err := c.Write([]byte("ping"))
	require.NoError(t, err)
	buf := make([]byte, 4)
	_, err = io.ReadFull(c, buf)
	require.NoError(t, err)
	require.Equal(t, "ping", string(buf))

	fp.Skynet = false
	require.NoError(t, v.RegisterForwardedPort(fp))
	_, refused = forwardingAsk(t, v, fp.Port)
	require.NotNil(t, refused, "registered again without skynet")
}
