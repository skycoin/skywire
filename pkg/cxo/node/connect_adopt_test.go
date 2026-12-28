// Package node pkg/cxo/node/connect_adopt_test.go c2-net-cxo
package node

import (
	"context"
	"testing"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	cxotransport "github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
)

// dmsgOnlyNodeConfig builds a DMSG-only config whose NodeID equals the dmsg client PK,
// as in production (treestore.NewWithDMSG).
func dmsgOnlyNodeConfig(prefix string, sk skycipher.SecKey) *Config {
	c := NewConfig()
	c.Logger.Prefix = "[" + prefix + "] "
	c.Config.InMemoryDB = true
	c.SecKey = sk
	c.TCP.Listen = ""
	c.TCP.ResponseTimeout = 2 * time.Second
	c.TCP.Pings = 0
	c.UDP.Listen = ""
	c.UDP.ResponseTimeout = 2 * time.Second
	c.UDP.Pings = 0
	c.RPC = ""
	if testing.Verbose() {
		c.Logger.Debug = true
	}
	return c
}

// TestConnectPKAdoptsExistingConn checks that a reverse ConnectPK adopts the inbound
// conn, since a second conn would close the one a fill runs over.
func TestConnectPKAdoptsExistingConn(t *testing.T) {
	const port = cxotransport.DefaultCXOPort

	env := dmsgtest.NewEnv(t, 30*time.Second)
	require.NoError(t, env.Startup(0, 1, 0, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)

	pkA, skA := cipher.GenerateKeyPair()
	pkB, skB := cipher.GenerateKeyPair()
	clientA, err := env.NewClientWithKeys(pkA, skA, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err)
	clientB, err := env.NewClientWithKeys(pkB, skB, &dmsg.Config{MinSessions: 1})
	require.NoError(t, err)

	var skAsky, skBsky skycipher.SecKey
	copy(skAsky[:], skA[:])
	copy(skBsky[:], skB[:])

	nodeA, err := NewNode(dmsgOnlyNodeConfig("A", skAsky))
	require.NoError(t, err)
	t.Cleanup(func() { _ = nodeA.Close() }) //nolint:errcheck
	nodeB, err := NewNode(dmsgOnlyNodeConfig("B", skBsky))
	require.NoError(t, err)
	t.Cleanup(func() { _ = nodeB.Close() }) //nolint:errcheck

	require.NoError(t, nodeA.EnableDMSG(cxotransport.NewDMSGFactory(dmsgcxo.Network{Client: clientA}, port)))
	require.NoError(t, nodeB.EnableDMSG(cxotransport.NewDMSGFactory(dmsgcxo.Network{Client: clientB}, port)))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// A dials B. Retry, because the dmsg server may still be registering B's session and the
	// first forward can fail with 202.
	var connAB *Conn
	require.Eventually(t, func() bool {
		connAB, err = nodeA.DMSG().ConnectPK(ctx, pkB)
		return err == nil && connAB != nil
	}, 10*time.Second, 100*time.Millisecond, "A could not connect to B: %v", err)

	// B's cxo NodeID for A is pkA (identity == dmsg PK).
	var idA skycipher.PubKey
	copy(idA[:], pkA[:])

	// Wait until B has registered the accepted inbound conn from A.
	var inbound *Conn
	require.Eventually(t, func() bool {
		c, ok := nodeB.hasPeer(idA)
		if ok {
			inbound = c
		}
		return ok
	}, 10*time.Second, 20*time.Millisecond, "B never registered the inbound conn from A")

	require.Equal(t, 1, len(nodeA.Connections()))
	require.Equal(t, 1, len(nodeB.Connections()))

	// Drop B's d.cs entry while the conn stays pk-registered, as happens between onConnInit
	// and addConn or between removeConn and closeConn.
	dmsgB := nodeB.DMSG()
	dmsgB.mx.Lock()
	delete(dmsgB.cs, pkA)
	dmsgB.mx.Unlock()

	// B dials back and d.cs misses. Without the adopt guard a second dial would close the
	// incumbent conn.
	reverse, err := nodeB.DMSG().ConnectPK(ctx, pkA)
	require.NoError(t, err)
	require.Same(t, inbound, reverse,
		"reverse ConnectPK must adopt the existing pk-registered conn, not dial a new one that evicts it")

	// Neither side churned, and the original A->B conn is still alive.
	require.Equal(t, 1, len(nodeA.Connections()))
	require.Equal(t, 1, len(nodeB.Connections()))
	require.True(t, connIsAlive(connAB), "A's original conn must survive the reverse dial")
	require.True(t, connIsAlive(inbound), "B's inbound conn must survive the reverse dial")
}
