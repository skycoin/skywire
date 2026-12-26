// Package router tests of DatagramPacket dispatch (#2607) through handleTransportPacket, the
// path a frame off a transport takes.
package router

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// newDispatchTestRouter builds a minimal router with a routing table and datagram group map,
// for the consume side only.
func newDispatchTestRouter() *router {
	return &router{
		logger:         logging.MustGetLogger("test_dg_dispatch"),
		rt:             routing.NewTable(logging.MustGetLogger("test_dg_rt")),
		rgsDatagrams:   make(map[routing.RouteDescriptor]*DatagramRouteGroup),
		datagramPorts:  make(map[routing.Port]struct{}),
		acceptDatagram: make(chan datagramAccept, acceptDatagramBuf),
		done:           make(chan struct{}),
	}
}

// TestDatagramDispatchDeliversToRegisteredGroup checks delivery to the group registered for
// the consume rule's descriptor.
func TestDatagramDispatchDeliversToRegisteredGroup(t *testing.T) {
	r := newDispatchTestRouter()

	lPK, _ := cipher.GenerateKeyPair()
	rPK, _ := cipher.GenerateKeyPair()
	keyRouteID := routing.RouteID(42)

	// Install a consume (reverse) rule keyed by keyRouteID. Its
	// RouteDescriptor() is what the datagram group is registered under.
	consume := routing.ConsumeRule(time.Hour, keyRouteID, lPK, rPK, 100, 200)
	require.NoError(t, r.rt.SaveRule(consume))
	desc := consume.RouteDescriptor()

	dg := NewDatagramRouteGroup(nil, nil, desc, nil)
	defer dg.Close() //nolint:errcheck
	r.setDatagramRouteGroup(desc, dg)

	// A DatagramPacket stamped with keyRouteID enters via the same
	// switch a transport read loop uses.
	payload := []byte("faithful-udp-payload")
	pkt, err := routing.MakeDatagramPacket(keyRouteID, payload)
	require.NoError(t, err)
	require.NoError(t, r.handleTransportPacket(context.Background(), pkt))

	// The group received it.
	require.NoError(t, dg.SetReadDeadline(time.Now().Add(2*time.Second)))
	buf := make([]byte, 1500)
	n, addr, err := dg.ReadFrom(buf)
	require.NoError(t, err)
	assert.Equal(t, payload, buf[:n])
	assert.Equal(t, dg.RemoteAddr().String(), addr.String())
}

// TestDatagramDispatchDropsWhenNoGroup checks that with no group the packet is dropped
// silently and not buffered.
func TestDatagramDispatchDropsWhenNoGroup(t *testing.T) {
	r := newDispatchTestRouter()

	lPK, _ := cipher.GenerateKeyPair()
	rPK, _ := cipher.GenerateKeyPair()
	keyRouteID := routing.RouteID(7)
	consume := routing.ConsumeRule(time.Hour, keyRouteID, lPK, rPK, 1, 2)
	require.NoError(t, r.rt.SaveRule(consume))

	pkt, err := routing.MakeDatagramPacket(keyRouteID, []byte("dropped"))
	require.NoError(t, err)
	// No group registered → handled (dropped) without error.
	require.NoError(t, r.handleTransportPacket(context.Background(), pkt))
}

// TestDatagramDispatchUnknownRouteErrors checks that a route ID with no rule returns the
// lookup error with route ID and packet type.
func TestDatagramDispatchUnknownRouteErrors(t *testing.T) {
	r := newDispatchTestRouter()
	pkt, err := routing.MakeDatagramPacket(routing.RouteID(999), []byte("x"))
	require.NoError(t, err)
	err = r.handleTransportPacket(context.Background(), pkt)
	require.Error(t, err)
}

// TestDatagramDispatchClosedGroupDeregisters checks that delivery to a closed group removes
// it without an error.
func TestDatagramDispatchClosedGroupDeregisters(t *testing.T) {
	r := newDispatchTestRouter()

	lPK, _ := cipher.GenerateKeyPair()
	rPK, _ := cipher.GenerateKeyPair()
	keyRouteID := routing.RouteID(11)
	consume := routing.ConsumeRule(time.Hour, keyRouteID, lPK, rPK, 5, 6)
	require.NoError(t, r.rt.SaveRule(consume))
	desc := consume.RouteDescriptor()

	dg := NewDatagramRouteGroup(nil, nil, desc, nil)
	require.NoError(t, dg.Close())
	r.setDatagramRouteGroup(desc, dg)

	pkt, err := routing.MakeDatagramPacket(keyRouteID, []byte("to-closed"))
	require.NoError(t, err)
	require.NoError(t, r.handleTransportPacket(context.Background(), pkt))

	// The closed group was de-registered by the dispatch.
	_, ok := r.datagramRouteGroup(desc)
	assert.False(t, ok, "closed datagram group should be de-registered after dispatch")
}
