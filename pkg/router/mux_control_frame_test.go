// Package router pkg/router/mux_control_frame_test.go c2-net-routing
//
// Tests the in-band control frame round trip with AEAD on and off, outside the data seq
// space.
package router

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// ctrlTestMux is a mux pair with KK AEAD when perFrame, else CRC-stamped.
func ctrlTestMux(t *testing.T, perFrame bool) (send, recv *routeMux) {
	t.Helper()
	log := logging.NewMasterLogger().PackageLogger("ctrl-frame-test")
	send = newRouteMux(log, true)
	recv = newRouteMux(log, true)
	send.legRehomeEnabled, recv.legRehomeEnabled = true, true
	if perFrame {
		nI, nR := kkPair(t)
		send.seal = func(seq uint32, pt []byte) []byte { return nI.SealWithNonce(uint64(seq), pt) }
		recv.open = func(seq uint32, ct []byte) ([]byte, error) { return nR.OpenWithNonce(uint64(seq), ct) }
	}
	return send, recv
}

// TestMuxControlFrameRoundTrip checks nonce, ports and flags survive inside an ordinary
// DataPacket.
func TestMuxControlFrameRoundTrip(t *testing.T) {
	for _, perFrame := range []bool{false, true} {
		name := "crc"
		if perFrame {
			name = "aead"
		}
		t.Run(name, func(t *testing.T) {
			send, recv := ctrlTestMux(t, perFrame)
			const routeID = routing.RouteID(77)
			const nonce = uint64(0xDEADBEEFCAFEF00D)
			body := routing.EncodeLegControlFrame(routing.LegControlKindRehome, nonce, 4242, 2424,
				routing.LegRehomeAck|routing.LegRehomeSplit)

			pkt, err := send.wrapControl(routeID, body)
			require.NoError(t, err)
			require.Equal(t, routing.DataPacket, pkt.Type(), "a control frame must ride a DataPacket")
			require.Equal(t, routeID, pkt.RouteID())
			require.True(t, isMuxCtrlSeq(pkt.SequenceNumber()), "a control frame takes a reserved-band sequence")
			if perFrame {
				require.NotContains(t, string(pkt.DataPayloadAfterSeq()), string(body[:4]),
					"a sealed control frame must not carry its body in the clear")
			}

			got, err := recv.unwrapControl(pkt.SequenceNumber(), pkt.DataPayloadAfterSeq())
			require.NoError(t, err)
			kind, gotNonce, srcPort, dstPort, flags, ok := routing.DecodeLegControlFrame(got)
			require.True(t, ok)
			require.Equal(t, routing.LegControlKindRehome, kind)
			require.Equal(t, nonce, gotNonce)
			require.Equal(t, routing.Port(4242), srcPort)
			require.Equal(t, routing.Port(2424), dstPort)
			require.Equal(t, routing.LegRehomeAck|routing.LegRehomeSplit, flags)

			// A tampered frame is refused, not half-read: AEAD rejects it, and
			// without AEAD the CRC32C over (seq ‖ body) does.
			bad := append([]byte(nil), pkt.DataPayloadAfterSeq()...)
			bad[0] ^= 0xFF
			_, err = recv.unwrapControl(pkt.SequenceNumber(), bad)
			require.Error(t, err, "a tampered control frame must be dropped")
		})
	}
}

// TestMuxControlFrameSequencesAreDistinct checks control frames never consume a data seq or
// repeat a nonce.
func TestMuxControlFrameSequencesAreDistinct(t *testing.T) {
	send, _ := ctrlTestMux(t, true)
	seen := make(map[uint32]bool)
	for i := range 64 {
		pkt, err := send.wrapControl(routing.RouteID(1), routing.EncodeLegControlFrame(
			routing.LegControlKindRehome, uint64(i), 1, 2, 0))
		require.NoError(t, err)
		seq := pkt.SequenceNumber()
		require.True(t, isMuxCtrlSeq(seq))
		require.False(t, seen[seq], "control sequence %d minted twice", seq)
		seen[seq] = true
	}
	// Not one data sequence was spent on them.
	require.Equal(t, uint32(0), send.writeSeqValue(), "control frames must not advance the data sequence")
}

// TestMuxControlFrameDoesNotEnterTheReorderSpace checks the frontier is unmoved and data
// around the frame delivers with no gap.
func TestMuxControlFrameDoesNotEnterTheReorderSpace(t *testing.T) {
	rg := createRouteGroup(DefaultRouteGroupConfig())
	defer func() {
		if err := rg.Close(); err != nil {
			t.Log("closing the test route group:", err)
		}
	}()
	log := logging.NewMasterLogger().PackageLogger("ctrl-frame-rg")
	rg.mux = newRouteMux(log, true)
	rg.mux.legRehomeEnabled = true
	handshakeSkip(rg)

	// The waiter the in-band ack must reach — the same map the raw packet
	// feeds, so the state machine is untouched by the change of dialect.
	const nonce = uint64(0x0102030405060708)
	ackCh := make(chan byte, 1)
	rehomeWaiters.Store(nonce, ackCh)
	defer rehomeWaiters.Delete(nonce)

	// Data frame seq 0 delivers.
	data0, _, err := rg.mux.wrapPayload(routing.RouteID(9), []byte("first"), uuid.Nil)
	require.NoError(t, err)
	require.NoError(t, rg.handlePacketNow(data0))
	require.Equal(t, uint32(1), rg.mux.reorderBuf.NextSeq())

	// A control frame between them: dispatched, not delivered, not buffered.
	ctrl, err := rg.mux.wrapControl(routing.RouteID(9), routing.EncodeLegControlFrame(
		routing.LegControlKindRehome, nonce, 1, 2, routing.LegRehomeAck))
	require.NoError(t, err)
	require.True(t, rg.isMuxControlPacket(ctrl))
	require.NoError(t, rg.handlePacketNow(ctrl))

	select {
	case flags := <-ackCh:
		require.Equal(t, routing.LegRehomeAck, flags, "the in-band ack must reach the waiting re-home")
	case <-time.After(2 * time.Second):
		t.Fatal("the in-band control frame never reached the re-home waiter")
	}
	require.Equal(t, uint32(1), rg.mux.reorderBuf.NextSeq(),
		"a control frame must not advance the reorder frontier")
	require.Equal(t, 0, rg.mux.reorderBuf.Pending(),
		"a control frame must not be buffered as an out-of-order data frame")

	// And the next data frame is still in order — no gap was manufactured.
	data1, _, err := rg.mux.wrapPayload(routing.RouteID(9), []byte("second"), uuid.Nil)
	require.NoError(t, err)
	require.NoError(t, rg.handlePacketNow(data1))
	require.Equal(t, uint32(2), rg.mux.reorderBuf.NextSeq())
	require.Equal(t, 0, rg.mux.reorderBuf.Pending())
}
