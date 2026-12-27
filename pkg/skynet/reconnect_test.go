// Package skynet pkg/skynet/reconnect_test.go c2-app-skynet
package skynet

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// tcpPair is a connected loopback pair, as net.Pipe has no buffer.
func tcpPair(t *testing.T) (local, far net.Conn) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer lis.Close() //nolint:errcheck
	far, err = net.Dial("tcp", lis.Addr().String())
	require.NoError(t, err)
	local, err = lis.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = local.Close(); _ = far.Close() }) //nolint:errcheck
	return local, far
}

func reconnectClient(dial DialRemoteFunc) *Client {
	pk, _ := cipher.GenerateKeyPair()
	c := NewClient(testLog(), pk, 80, 0, dial)
	c.SetReconnect(5 * time.Millisecond)
	return c
}

func requireEnds(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the dial goes on")
	}
}

func TestReconnectEndsWithLocalConn(t *testing.T) {
	c := reconnectClient(func() (net.Conn, error) { return nil, io.ErrClosedPipe })
	local, far := tcpPair(t)
	done := make(chan struct{})
	go func() { c.handleLocalConn(local); close(done) }()

	// A request sent before the close must not hide the close.
	_, err := far.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	require.NoError(t, err)
	require.NoError(t, far.Close())
	requireEnds(t, done)
}

func TestReconnectEndsWithClient(t *testing.T) {
	c := reconnectClient(func() (net.Conn, error) { return nil, io.ErrClosedPipe })
	local, _ := tcpPair(t)
	done := make(chan struct{})
	go func() { c.handleLocalConn(local); close(done) }()
	require.NoError(t, c.Close())
	requireEnds(t, done)
}

// What the local side sent during the outage reaches the remote, in order.
func TestReconnectKeepsEarlyBytes(t *testing.T) {
	var calls atomic.Int32
	remote, server := tcpPair(t)
	c := reconnectClient(func() (net.Conn, error) {
		if calls.Add(1) < 5 {
			return nil, io.ErrClosedPipe
		}
		return PortConn{Conn: remote}, nil
	})
	local, far := tcpPair(t)
	go c.handleLocalConn(local)

	_, err := far.Write([]byte("early "))
	require.NoError(t, err)
	time.Sleep(60 * time.Millisecond)
	_, err = far.Write([]byte("late"))
	require.NoError(t, err)
	require.NoError(t, server.SetReadDeadline(time.Now().Add(3*time.Second)))
	require.Equal(t, "early late", string(readN(t, server, 10)))

	_, err = server.Write([]byte("reply"))
	require.NoError(t, err)
	require.NoError(t, far.SetReadDeadline(time.Now().Add(3*time.Second)))
	require.Equal(t, "reply", string(readN(t, far, 5)))
}
