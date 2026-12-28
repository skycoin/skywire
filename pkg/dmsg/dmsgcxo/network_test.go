// Package dmsgcxo pkg/dmsg/dmsgcxo/network_test.go c1-net-dmsg
package dmsgcxo

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
)

func TestNetwork(t *testing.T) {
	env := dmsgtest.NewEnv(t, dmsgtest.DefaultTimeout)
	require.NoError(t, env.Startup(0, 1, 0, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)

	pkA, skA := cipher.GenerateKeyPair()
	pkB, skB := cipher.GenerateKeyPair()
	a, err := env.NewClientWithKeys(pkA, skA, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err)
	b, err := env.NewClientWithKeys(pkB, skB, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err)

	const port = 50
	network := Network{Client: b}
	lis, err := network.Listen(port)
	require.NoError(t, err)

	taken, err := network.Listen(port)
	require.Error(t, err)
	require.True(t, taken == nil, "a failed Listen must return a plain nil")

	accepted := make(chan net.Addr, 1)
	go func() {
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		accepted <- conn.RemoteAddr()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), dmsgtest.DefaultTimeout)
	defer cancel()
	conn, err := Network{Client: a}.Dial(ctx, pkB, port)
	require.NoError(t, err)
	defer conn.Close() //nolint:errcheck

	select {
	case addr := <-accepted:
		pk, ok := network.AddrPK(addr)
		require.True(t, ok)
		require.True(t, pk == pkA, "the accepted address names the dialer")
	case <-ctx.Done():
		t.Fatal("no stream accepted")
	}

	_, ok := network.AddrPK(&net.TCPAddr{})
	require.False(t, ok)
}

func TestNetworkDialer(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	ours, theirs := net.Pipe()
	defer ours.Close()   //nolint:errcheck
	defer theirs.Close() //nolint:errcheck

	var dialed dmsg.Addr
	network := Network{Dialer: func(_ context.Context, addr dmsg.Addr) (net.Conn, error) {
		dialed = addr
		return ours, nil
	}}
	conn, err := network.Dial(context.Background(), pk, 57)
	require.NoError(t, err)
	require.True(t, conn == ours)
	require.True(t, dialed == dmsg.Addr{PK: pk, Port: 57})
}
