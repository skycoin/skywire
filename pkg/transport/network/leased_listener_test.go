package network

import (
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLeasedListenerOutlivesALease replaces the client of a shared port.
func TestLeasedListenerOutlivesALease(t *testing.T) {
	master, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	shared := newLeasedListener(master)
	old := shared.lease()
	oldEnded := make(chan error, 1)
	go func() {
		_, err := old.Accept()
		oldEnded <- err
	}()
	next := shared.lease()
	require.NoError(t, old.Close())
	require.NoError(t, old.Close())
	require.ErrorIs(t, <-oldEnded, net.ErrClosed)

	for range 3 {
		c, err := net.Dial("tcp", master.Addr().String())
		require.NoError(t, err)
		conn, err := next.Accept()
		require.NoError(t, err)
		require.Equal(t, c.LocalAddr().String(), conn.RemoteAddr().String())
		require.NoError(t, conn.Close())
		require.NoError(t, c.Close())
	}

	require.NoError(t, master.Close())
	_, err = next.Accept()
	require.True(t, errors.Is(err, net.ErrClosed), "got %v", err)
	_, err = shared.lease().Accept()
	require.Error(t, err)
}
