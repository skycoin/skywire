package visor

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skynet"
	"github.com/skycoin/skywire/pkg/skyroute"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// pkPipeConn is a route group stand-in that names its peer, as the
// appnet-wrapped route conn does in production.
type pkPipeConn struct {
	net.Conn
	pk cipher.PubKey
}

func (c *pkPipeConn) RemotePK() cipher.PubKey { return c.pk }

// slowReplyConn pauses after the client's port request, as a real route's
// latency does, so the reply and the service's banner are both queued on the
// stream before the client reads the reply.
type slowReplyConn struct {
	net.Conn
	once sync.Once
}

func (c *slowReplyConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.once.Do(func() { time.Sleep(200 * time.Millisecond) })
	return n, err
}

// TestSkyForwardingMux_ServeBannerAfterReplyCarriesData runs the skynet-client
// forward against a serve entry with ProxyAddr and a whitelist over the port 59
// mux path, with a server that speaks first like sshd, and checks bytes flow.
func TestSkyForwardingMux_ServeBannerAfterReplyCarriesData(t *testing.T) {
	const servedPort = 2222
	const banner = "SSH-2.0-test\r\n"

	backend, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer backend.Close() //nolint:errcheck
	go func() {
		for {
			c, err := backend.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()                //nolint:errcheck
				_, _ = c.Write([]byte(banner)) //nolint:errcheck
				_, _ = io.Copy(c, c)           //nolint:errcheck
			}(c)
		}
	}()

	clientPK, _ := cipher.GenerateKeyPair()
	serverPK, _ := cipher.GenerateKeyPair()

	v := &Visor{
		services:       NewServiceRegistry(),
		forwardedPorts: NewForwardedPorts(""),
		allowed:        allowedPortsState{ports: map[int]bool{}, mu: new(sync.RWMutex)},
	}
	require.NoError(t, v.RegisterForwardedPort(visorapi.ForwardedPort{
		Port:          servedPort,
		Skynet:        true,
		ShowOnLanding: true,
		ProxyAddr:     backend.Addr().String(),
		Whitelist:     []cipher.PubKey{clientPK},
	}))
	log := logging.MustGetLogger("skyfwd_serve_proxy_test")

	serverEnd, clientEnd := net.Pipe()
	go serveSkyForwardingMuxSession(log, &pkPipeConn{Conn: serverEnd, pk: clientPK}, v)

	pool := skyroute.New(time.Minute, nil)
	defer pool.Close() //nolint:errcheck
	dialRemote := func() (net.Conn, error) {
		stream, err := pool.OpenStream(context.Background(), serverPK.Hex(), func(context.Context, uint16) (net.Conn, error) {
			return clientEnd, nil
		})
		if err != nil {
			return nil, err
		}
		return &slowReplyConn{Conn: stream}, nil
	}

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	localPort := probe.Addr().(*net.TCPAddr).Port
	require.NoError(t, probe.Close())

	client := skynet.NewClient(logging.MustGetLogger("skynet_client_test"), serverPK, servedPort, localPort, dialRemote)
	go client.Serve()    //nolint:errcheck
	defer client.Close() //nolint:errcheck

	var local net.Conn
	require.Eventually(t, func() bool {
		local, err = net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	defer local.Close() //nolint:errcheck
	require.NoError(t, local.SetDeadline(time.Now().Add(5*time.Second)))

	_, err = local.Write([]byte("SSH-2.0-client\r\n"))
	require.NoError(t, err)

	r := bufio.NewReader(local)
	line, err := r.ReadString('\n')
	require.NoError(t, err, "banner never arrived through the forward")
	require.Equal(t, banner, line)
	line, err = r.ReadString('\n')
	require.NoError(t, err, "echo never arrived through the forward")
	require.Equal(t, "SSH-2.0-client\r\n", line)
}
