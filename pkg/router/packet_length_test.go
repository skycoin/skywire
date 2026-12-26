package router

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// TestShortPacketsDoNotPanic sends every packet type, with payloads from empty
// to longer than any fixed part, over a relayed and a local route.
func TestShortPacketsDoNotPanic(t *testing.T) {
	r := newDispatchTestRouter()
	local, _ := cipher.GenerateKeyPair()
	remote, _ := cipher.GenerateKeyPair()
	relayed := routing.IntermediaryForwardRule(time.Hour, 1, 2, [16]byte{1})
	require.NoError(t, r.rt.SaveRule(relayed))
	consume := routing.ConsumeRule(time.Hour, 3, local, remote, 100, 200)
	require.NoError(t, r.rt.SaveRule(consume))

	short := map[routing.PacketType]int{
		routing.ClosePacket: 1, routing.HandshakePacket: 1, routing.PingPacket: 16,
		routing.PongPacket: 8, routing.SACKPacket: 5, routing.RepairPacket: 7,
	}
	for kind, required := range short {
		for size := range required {
			for _, id := range []routing.RouteID{1, 3} {
				packet := routing.MakeHandshakePacketRaw(id, make([]byte, size))
				packet[routing.PacketTypeOffset] = byte(kind)
				require.NotPanics(t, func() {
					require.ErrorIs(t, r.handleTransportPacket(context.Background(), packet),
						routing.ErrPayloadTooShort, "%s with %d bytes", kind, size)
				})
			}
		}
		whole := routing.MakeHandshakePacketRaw(1, make([]byte, required))
		whole[routing.PacketTypeOffset] = byte(kind)
		require.NoError(t, whole.ValidatePayloadSize(), kind)
	}
}

// TestBuiltPacketsAreLongEnough keeps the limits in step with the packets this
// program sends.
func TestBuiltPacketsAreLongEnough(t *testing.T) {
	repair, err := routing.MakeRepairPacket(1, 1, 0, 0, nil)
	require.NoError(t, err)
	failure, err := routing.MakeErrorPacket(1, nil)
	require.NoError(t, err)
	for _, packet := range []routing.Packet{
		repair, failure, routing.MakeClosePacket(1, routing.CloseRequested), routing.MakeKeepAlivePacket(1),
		routing.MakePingPacket(1, 0, 0), routing.MakePongPacket(1, 0), routing.MakeSACKPacket(1, 0, nil),
		routing.MakeHandshakePacket(1, false, 0),
	} {
		require.NoError(t, packet.ValidatePayloadSize())
	}
}

// TestDatagramHandleDuringClose delivers datagrams while the group closes.
func TestDatagramHandleDuringClose(t *testing.T) {
	local, _ := cipher.GenerateKeyPair()
	remote, _ := cipher.GenerateKeyPair()
	desc := routing.NewRouteDescriptor(local, remote, 1, 2)
	packet, err := routing.MakeDatagramPacket(1, []byte("x"))
	require.NoError(t, err)
	for range 2000 {
		dg := NewDatagramRouteGroup(nil, nil, desc, nil)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 2 {
			wg.Go(func() {
				<-start
				for range 20 {
					_ = dg.Handle(packet) //nolint:errcheck
				}
			})
		}
		close(start)
		require.NoError(t, dg.Close())
		wg.Wait()
		_, _, err := dg.ReadFrom(make([]byte, 8))
		for err == nil { // datagrams queued before the close
			_, _, err = dg.ReadFrom(make([]byte, 8))
		}
		require.ErrorIs(t, err, ErrClosed)
	}
}
