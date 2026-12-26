// Package router pkg/router/handshake_early_data_test.go c2-net-routing
package router

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
)

// handshakeSkip marks a group as past its handshake, for tests that have none.
func handshakeSkip(rg *RouteGroup) {
	rg.handshakeProcessedOnce.Do(func() { close(rg.handshakeProcessed) })
}

// TestDataBeforeTheHandshakeWaitsForIt covers a data packet that overtakes the
// handshake on another leg. It must not settle the group as unencrypted.
func TestDataBeforeTheHandshakeWaitsForIt(t *testing.T) {
	peer, _, _ := createMuxRouteGroup(t, 1)
	defer peer.Close() //nolint:errcheck
	rg, _, _ := createMuxRouteGroup(t, 1)
	defer rg.Close() //nolint:errcheck
	rg.mux = nil
	rid := rg.legs[0].rvs.KeyRouteID()

	early, _, err := peer.mux.wrapPayload(rid, []byte("early"), uuid.Nil)
	require.NoError(t, err)
	require.NoError(t, rg.handlePacketNow(early))
	require.False(t, rg.handshakeComplete())

	require.NoError(t, rg.handlePacketNow(routing.MakeHandshakePacket(rid, true, routing.CapMux)))
	require.True(t, rg.handshakeComplete())
	require.True(t, rg.encrypt)
	require.NotNil(t, rg.mux)

	select {
	case got := <-rg.readCh:
		require.Equal(t, "early", string(got))
	case <-time.After(time.Second):
		t.Fatal("the early packet was not delivered after the handshake")
	}
}

func legAckTimeoutShort(t *testing.T) {
	t.Helper()
	name := routersettings.LegRehomeAckTimeout.Name()
	require.NoError(t, routersettings.SetValue(name, int64(100*time.Millisecond)))
	t.Cleanup(func() { require.NoError(t, routersettings.SetValue(name, int64(5*time.Second))) })
}

// TestLateRehomeAckFinishesTheMove: the peer moves its end before it acks, so
// an ack that misses the timeout must still move this end.
func TestLateRehomeAckFinishesTheMove(t *testing.T) {
	legAckTimeoutShort(t)
	leg := symmetric("slow", 2*emuMB, 600*time.Millisecond, 2*emuMB)
	g, s := oldRelayRigPair(t, leg, leg)

	require.ErrorIs(t, rehomeChain(g.A.rg, s.A.rg), ErrRehomeNoAck)
	require.Eventually(t, func() bool {
		a, b := g.AddedLegs()
		return a == 2 && b == 2 && s.A.rg.isClosed() && s.B.rg.isClosed()
	}, 10*time.Second, 20*time.Millisecond)
	require.False(t, g.B.rg.isClosed())

	x := g.Transfer(emuDown, emuMB, emuTimeout)
	require.True(t, x.HashOK, "got %d/%d", x.Got, x.Bytes)
}
