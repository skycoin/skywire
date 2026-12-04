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

// serveForwardCase is one shape of a skynet-client forward to a serve entry.
type serveForwardCase struct {
	name      string
	whitelist bool
	mux       bool // port 59 yamux path, else the 1:1 port 57 path
	// hiddenService registers a built-in hidden service on the served port,
	// as the visor does for the pty host on port 22.
	hiddenService bool
}

// TestSkyForwarding_ServeEntryCarriesDelayedBanner forwards to a serve entry
// whose backend sends its banner 10 ms after accepting, like sshd on a Pi.
func TestSkyForwarding_ServeEntryCarriesDelayedBanner(t *testing.T) {
	for _, tc := range []serveForwardCase{
		{name: "mux whitelist", whitelist: true, mux: true},
		{name: "mux open", mux: true},
		{name: "raw whitelist", whitelist: true},
		{name: "raw open"},
		{name: "mux whitelist hidden service", whitelist: true, mux: true, hiddenService: true},
		{name: "raw open hidden service", hiddenService: true},
	} {
		t.Run(tc.name, func(t *testing.T) { serveForwardRun(t, tc) })
	}
}

func serveForwardRun(t *testing.T, tc serveForwardCase) {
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
				defer c.Close() //nolint:errcheck
				time.Sleep(10 * time.Millisecond)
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
	if tc.hiddenService {
		v.services.RegisterHidden(servedPort, "pty", func(c net.Conn) { _ = c.Close() }) //nolint:errcheck
	}
	fp := visorapi.ForwardedPort{
		Port:      servedPort,
		Skynet:    true,
		ProxyAddr: backend.Addr().String(),
	}
	if tc.whitelist {
		fp.Whitelist = []cipher.PubKey{clientPK}
	}
	require.NoError(t, v.RegisterForwardedPort(fp))
	log := logging.MustGetLogger("skyfwd_serve_hidden_test")

	pool := skyroute.New(time.Minute, nil)
	defer pool.Close() //nolint:errcheck
	var muxOnce sync.Once
	dialRemote := func() (net.Conn, error) {
		serverEnd, clientEnd := net.Pipe()
		routeConn := &pkPipeConn{Conn: serverEnd, pk: clientPK}
		if !tc.mux {
			go handleServerConn(log, routeConn, v)
			return clientEnd, nil
		}
		return pool.OpenStream(context.Background(), serverPK.Hex(), func(context.Context, uint16) (net.Conn, error) {
			muxOnce.Do(func() { go serveSkyForwardingMuxSession(log, routeConn, v) })
			return clientEnd, nil
		})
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
