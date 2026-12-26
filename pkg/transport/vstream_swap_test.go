package transport

import (
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// TestStreamsEndWithTheirConnection lets a restarted peer dial again and use a
// stream id of its former life.
func TestStreamsEndWithTheirConnection(t *testing.T) {
	tm := newTestManager(t)
	peer := mustPK(t)
	mt, _ := servingTransport(t, tm, peer, types.STCPR)
	mt.connReplaced = tm.fireTransportClosed
	mux := NewVStreamMux(tm, routing.SkynetForwardPacket, logging.MustGetLogger("swap-test"))
	syn := buildVStreamPacket(routing.SkynetForwardPacket, 1, peer, VStreamFlagSyn, nil)

	mux.HandlePacket(syn, mt)
	old, err := mux.Accept()
	require.NoError(t, err)
	mt.setTransport(newMemTransport())
	_, err = old.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)

	mux.HandlePacket(syn, mt)
	next, err := mux.Accept()
	require.NoError(t, err)
	require.NoError(t, old.Close())
	mux.HandlePacket(buildVStreamPacket(routing.SkynetForwardPacket, 1, peer, VStreamFlagData, []byte("hi")), mt)
	got := make([]byte, 2)
	_, err = io.ReadFull(next, got)
	require.NoError(t, err)
	require.Equal(t, "hi", string(got))
}

// TestStreamCloseSparesItsSuccessor has two streams with one id.
func TestStreamCloseSparesItsSuccessor(t *testing.T) {
	tm := newTestManager(t)
	peer := mustPK(t)
	mt, _ := servingTransport(t, tm, peer, types.STCPR)
	mux := NewVStreamMux(tm, routing.SkynetForwardPacket, logging.MustGetLogger("swap-test"))
	syn := buildVStreamPacket(routing.SkynetForwardPacket, 1, peer, VStreamFlagSyn, nil)
	mux.HandlePacket(syn, mt)
	old, err := mux.Accept()
	require.NoError(t, err)
	mux.HandlePacket(syn, mt)
	old.closeSilently()
	require.Equal(t, 1, mux.Stats().Streams)
}

// TestRelayEndsTheLegThatIsLeft closes one of the two transports of a relay.
func TestRelayEndsTheLegThatIsLeft(t *testing.T) {
	tm := newTestManager(t)
	origin, originSK := cipher.GenerateKeyPair()
	dst := mustPK(t)
	in, _ := servingTransport(t, tm, origin, types.STCPR)
	out, _ := servingTransport(t, tm, dst, types.SUDPH)
	link := &linkTransport{memTransport: newMemTransport(), pkts: make(chan []byte, 8)}
	in.setTransport(link)
	tm.track(in)
	tm.track(out)
	out.queueDeletion = func(uuid.UUID) {}
	mux := NewVStreamMux(tm, routing.SkynetForwardPacket, logging.MustGetLogger("swap-test"))
	mux.HandlePacket(buildRelaySyn(t, 9, origin, originSK, dst, 9, false), in)
	require.Equal(t, int64(1), mux.relayCount.Load())

	out.closeWith("test")
	require.Zero(t, mux.relayCount.Load())
	select {
	case p := <-link.pkts:
		fin := parseVStream(t, p)
		require.Equal(t, uint64(9), fin.streamID)
		require.NotZero(t, fin.flags&VStreamFlagFin)
	case <-time.After(5 * time.Second):
		t.Fatal("the origin was not told")
	}
}
