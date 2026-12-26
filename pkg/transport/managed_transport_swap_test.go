// Package transport pkg/transport/managed_transport_swap_test.go c2-net-transport
package transport

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/routing"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// A re-dial swaps the conn under a live transport. The old conn's read error must not close
// the transport.
func TestReadLoopSurvivesConnSwap(t *testing.T) {
	tm := newTestManager(t)
	remote := mustPK(t)
	fc := &fakeClient{pk: tm.Conf.PubKey, sk: tm.Conf.SecKey, typ: types.STCPR}
	mt := NewManagedTransport(ManagedTransportConfig{
		client:   fc,
		DC:       NewDiscoveryMock(),
		LS:       InMemoryTransportLogStore(),
		RemotePK: remote,
	})
	old := newBlockingTransport(tm.Conf.PubKey, remote)
	mt.setTransport(old)
	tm.mx.Lock()
	tm.tps[mt.Entry.ID] = mt
	tm.mx.Unlock()
	tm.track(mt)

	readCh := make(chan routing.Packet, 8)
	go mt.Serve(readCh)
	time.Sleep(50 * time.Millisecond) // readLoop is now blocked in old.Read

	near, far := net.Pipe()
	defer far.Close() //nolint:errcheck
	newC := &pipeTransport{Conn: near, lpk: tm.Conf.PubKey, rpk: remote, nw: types.STCPR}
	mt.transportMx.Lock()
	mt.setTransport(newC) // closes old → its Read returns EOF in readLoop
	mt.transportMx.Unlock()

	pkt, err := routing.MakeDataPacket(routing.RouteID(7), []byte("after the swap"))
	require.NoError(t, err)
	go func() { _, _ = far.Write(pkt) }() //nolint:errcheck

	select {
	case got := <-readCh:
		require.Equal(t, pkt, got)
	case <-time.After(3 * time.Second):
		t.Fatal("a packet on the new conn never reached readCh: readLoop died with the old conn")
	}
	require.False(t, mt.Closed(), "the transport must survive the conn swap")
	for _, ev := range tm.Events() {
		require.NotEqual(t, "close", ev.Event, "no close event may be recorded for a swapped transport: %+v", ev)
	}
	mt.close()
}
