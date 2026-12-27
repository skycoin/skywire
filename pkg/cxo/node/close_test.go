// Package node pkg/cxo/node/close_test.go c2-net-cxo
package node

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// A connection whose handshake ends after Close has listed them is closed.
func TestConnThatOutlastsCloseIsClosed(t *testing.T) {
	a, b := getTestNodeNotListen("a"), getTestNode("b")
	defer a.Close() //nolint:errcheck
	defer b.Close() //nolint:errcheck
	a.closed.Store(true)
	_, err := a.TCP().Connect(b.TCP().Address())
	require.ErrorIs(t, err, ErrClosed)
	require.Eventually(t, func() bool { return len(a.Connections()) == 0 }, 5*time.Second, 10*time.Millisecond)
}

// A peer that accepts and stays silent holds a connect no longer than its context.
func TestConnectEndsWithItsContext(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close() //nolint:errcheck
	conf := getTestConfigNotListen("a")
	conf.TCP.ResponseTimeout = time.Minute
	n, err := NewNode(conf)
	require.NoError(t, err)
	defer n.Close() //nolint:errcheck
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = n.TCP().ConnectContext(ctx, l.Addr().String())
	require.Error(t, err)
	require.Less(t, time.Since(start), 5*time.Second)
}

func TestSubscribeEndsWithItsContext(t *testing.T) {
	a, b := getTestNodeNotListen("a"), getTestNode("b")
	defer a.Close() //nolint:errcheck
	defer b.Close() //nolint:errcheck
	c, err := a.TCP().Connect(b.TCP().Address())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pk, _ := cipher.GenerateKeyPair()
	require.ErrorIs(t, c.SubscribeContext(ctx, pk), context.Canceled)
}

func TestDeadConnIsNotCached(t *testing.T) {
	a, b := getTestNodeNotListen("a"), getTestNode("b")
	defer a.Close() //nolint:errcheck
	defer b.Close() //nolint:errcheck
	c, err := a.TCP().Connect(b.TCP().Address())
	require.NoError(t, err)
	addr := c.Address()
	require.NoError(t, c.Close())
	require.Eventually(t, func() bool { return !connIsAlive(c) }, 5*time.Second, 10*time.Millisecond)
	a.TCP().addConn(c)
	require.Nil(t, a.TCP().getConn(addr))
}

// The connection that sent a waiting Root is gone, and another one has the Root.
func TestWaitingRootTakesAnotherConn(t *testing.T) {
	n := getTestNodeNotListen("a")
	defer n.Close() //nolint:errcheck
	gone, other := new(Conn), &Conn{n: n}
	f := newTestFillHead(n)
	f.cs = knownRoots{gone: {7}, other: {7}}
	f.p = connRoot{c: gone, r: &registry.Root{Seq: 7}}
	f.handleDelConn(gone)
	require.Same(t, other, f.sourceOf(f.p).c)
}
