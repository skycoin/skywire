// Package visor pkg/visor/forward_conns_test.go c3-vis-core
package visor

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// addrConn is a connection from the given peer address.
type addrConn struct {
	net.Conn
	peer net.Addr
}

func (c addrConn) RemoteAddr() net.Addr { return c.peer }

// An open connection must end when its key loses access to the port.
func TestForwardedConnEndsWithAccess(t *testing.T) {
	service, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer service.Close() //nolint:errcheck
	go func() {
		for {
			c, err := service.Accept()
			if err != nil {
				return
			}
			go io.Copy(c, c) //nolint:errcheck
		}
	}()

	const port = 18091
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	v := forwardTestVisor(t)
	entry := visorapi.ForwardedPort{Port: port, Skynet: true, ProxyAddr: service.Addr().String(), Whitelist: []cipher.PubKey{a, b}}
	require.NoError(t, v.RegisterForwardedPort(entry))

	dial := func(pk cipher.PubKey) net.Conn {
		near, far := net.Pipe()
		t.Cleanup(func() { near.Close() }) //nolint:errcheck,gosec
		go v.serveForwardConn(addrConn{far, dmsg.Addr{PK: pk, Port: 1}}, port, "dmsg", v.log)
		return near
	}
	echoed := func(c net.Conn) error {
		_ = c.SetDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck // fails on a closed pipe
		if _, err := c.Write([]byte("ping")); err != nil {
			return err
		}
		_, err := io.ReadFull(c, make([]byte, 4))
		return err
	}
	ofA, ofB := dial(a), dial(b)
	require.NoError(t, echoed(ofA))
	require.NoError(t, echoed(ofB))

	entry.Whitelist = []cipher.PubKey{b}
	require.NoError(t, v.UpdateForwardedPort(entry))
	require.Error(t, echoed(ofA), "a removed key keeps its connection")
	require.NoError(t, echoed(ofB), "a listed key lost its connection")

	require.NoError(t, v.DeregisterTCPPort(port))
	require.Error(t, echoed(ofB), "a connection outlived its port")
	require.Eventually(t, func() bool {
		v.forwardConns.mu.Lock()
		defer v.forwardConns.mu.Unlock()
		return len(v.forwardConns.ports) == 0
	}, 5*time.Second, 10*time.Millisecond)
}
