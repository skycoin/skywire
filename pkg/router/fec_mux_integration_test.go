package router

import (
	"github.com/google/uuid"

	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// TestFECMuxWiredReconstructsSlowLegFrame checks with noise on that a missing frame stalls
// the frontier and one repair rebuilds it and drains the rest.
func TestFECMuxWiredReconstructsSlowLegFrame(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("fec-wired-test")
	nI, nR := kkPair(t)

	send := newRouteMux(log, true)
	send.seal = func(seq uint32, pt []byte) []byte { return nI.SealWithNonce(uint64(seq), pt) }
	send.fecEnabled = true
	send.fecInit()
	send.growLegs(2) // multi-leg so FEC activates (single-leg is intentionally skipped)
	require.True(t, send.fecEnabled, "sender FEC must initialize")

	recv := newRouteMux(log, true)
	recv.open = func(seq uint32, ct []byte) ([]byte, error) { return nR.OpenWithNonce(uint64(seq), ct) }
	recv.fecEnabled = true
	recv.fecInit()
	require.True(t, recv.fecEnabled, "receiver FEC must initialize")

	const routeID = routing.RouteID(7)
	const k = fecDefaultKDefault // one full block

	// Sender: wrap K frames. The striper (fed the sealed payload) returns the R
	// repair frames when the block completes; capture them.
	plain := make([][]byte, k)
	packets := make([]routing.Packet, k)
	for i := range k {
		plain[i] = []byte(fmt.Sprintf("frame-%02d-the-quick-brown-fox-jumps", i))
		pkt, seq, err := send.wrapPayload(routeID, plain[i], uuid.Nil)
		require.NoError(t, err)
		require.Equal(t, uint32(i), seq)
		packets[i] = pkt
	}
	repair := send.fecDrainRepairs()
	require.Len(t, repair, fecDefaultRDefault, "a completed block must queue R repair frames")

	// Deliver all frames but seq 3, the slow-leg victim, so the frontier stalls there.
	const missing = 3
	var got [][]byte
	for i := range k {
		if i == missing {
			continue
		}
		p := packets[i]
		delivered, _ := recv.deliverData(nil, p.SequenceNumber(), p.DataPayloadAfterSeq())
		got = append(got, delivered...)
	}
	// HoL proof: only the contiguous prefix before the gap (0,1,2) came out.
	require.Len(t, got, missing, "frontier must be HoL-blocked at the missing seq")
	for i := range missing {
		require.Equal(t, plain[i], got[i], "pre-gap frame %d delivered intact", i)
	}

	// One repair gives K symbols, so seq 3 is rebuilt and the frontier drains.
	rf := repair[0]
	more := recv.fecOnRecvRepair(rf.blockID, rf.idx, rf.symLen, rf.symbol)
	got = append(got, more...)

	require.Len(t, got, k, "every frame must be delivered after FEC reconstruction")
	for i := range k {
		require.Equal(t, plain[i], got[i], "frame %d delivered in order and intact (FEC-reconstructed where missing)", i)
	}
}

// TestFECMuxWiredInertWhenDisabled checks that without FEC there are no repairs and delivery
// matches the plain mux.
func TestFECMuxWiredInertWhenDisabled(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("fec-inert-test")
	send := newRouteMux(log, true) // fecEnabled stays false
	recv := newRouteMux(log, true)

	const routeID = routing.RouteID(9)
	const n = fecDefaultKDefault * 2
	plain := make([][]byte, n)
	for i := range n {
		plain[i] = []byte(fmt.Sprintf("plain-%02d", i))
		pkt, _, err := send.wrapPayload(routeID, plain[i], uuid.Nil)
		require.NoError(t, err)
		delivered, _ := recv.deliverData(nil, pkt.SequenceNumber(), pkt.DataPayloadAfterSeq())
		require.Len(t, delivered, 1, "in-order delivery, one frame at a time")
		require.Equal(t, plain[i], delivered[0])
	}
	require.Empty(t, send.fecDrainRepairs(), "no repair frames when FEC disabled")
}

// TestFECMuxTailFlushProtectsPartialBlock checks that padding completes a partial block so a
// lost tail frame is rebuilt, and padding never reaches the app.
func TestFECMuxTailFlushProtectsPartialBlock(t *testing.T) {
	for _, deliveryCRC := range []bool{false, true} {
		t.Run(fmt.Sprintf("delivery CRC %v", deliveryCRC), func(t *testing.T) { runFECTailFlush(t, deliveryCRC) })
	}
}

func runFECTailFlush(t *testing.T, deliveryCRC bool) {
	log := logging.NewMasterLogger().PackageLogger("fec-tailflush-test")
	nI, nR := kkPair(t)

	send := newRouteMux(log, true)
	send.seal = func(seq uint32, pt []byte) []byte { return nI.SealWithNonce(uint64(seq), pt) }
	send.fecEnabled = true
	send.fecInit()
	send.growLegs(2) // multi-leg so FEC activates (single-leg is intentionally skipped)

	recv := newRouteMux(log, true)
	recv.open = func(seq uint32, ct []byte) ([]byte, error) { return nR.OpenWithNonce(uint64(seq), ct) }
	recv.fecEnabled = true
	recv.fecInit()

	send.deliveryCRC, recv.deliveryCRC = deliveryCRC, deliveryCRC

	const routeID = routing.RouteID(11)
	const k = fecDefaultKDefault
	const jReal = 5 // a partial block: 5 real frames, then the stream goes idle

	// helper: collect only non-empty delivered frames (the mux loop filters empties)
	var got [][]byte
	deliver := func(pkt routing.Packet) {
		d, _ := recv.deliverData(nil, pkt.SequenceNumber(), pkt.DataPayloadAfterSeq())
		for _, x := range d {
			if len(x) == 0 {
				continue
			}
			got = append(got, x)
		}
	}

	// Sender: j real frames.
	plain := make([][]byte, jReal)
	realPkts := make([]routing.Packet, jReal)
	for i := range jReal {
		plain[i] = []byte(fmt.Sprintf("tail-frame-%02d-payload", i))
		pkt, seq, err := send.wrapPayload(routeID, plain[i], uuid.Nil)
		require.NoError(t, err)
		require.Equal(t, uint32(i), seq)
		realPkts[i] = pkt
	}
	require.Empty(t, send.fecDrainRepairs(), "partial block must not emit repair yet")

	// Idle flush: emit K-j empty padding frames (what writePaddingFrame does). The
	// K-th frame completes the block and Add queues the repair.
	padPkts := make([]routing.Packet, 0, k-jReal)
	for i := jReal; i < k; i++ {
		var empty []byte
		pkt, seq, err := send.wrapPayload(routeID, empty, uuid.Nil)
		require.NoError(t, err)
		require.Equal(t, uint32(i), seq)
		padPkts = append(padPkts, pkt)
	}
	repair := send.fecDrainRepairs()
	require.Len(t, repair, fecDefaultRDefault, "the flush must complete the block and emit R repair frames")

	// Receiver: deliver every real frame EXCEPT the slow-leg victim (seq 2), plus
	// all padding frames. Frontier stalls at seq 2.
	const missing = 2
	for i := range jReal {
		if i == missing {
			continue
		}
		deliver(realPkts[i])
	}
	for _, p := range padPkts {
		deliver(p)
	}
	require.Len(t, got, missing, "frontier HoL-blocked at the missing tail frame; only pre-gap real frames delivered")

	// Repair arrives → reconstruct seq 2 → frontier drains the rest (real 3,4;
	// padding 5..7 filtered).
	rf := repair[0]
	more := recv.fecOnRecvRepair(rf.blockID, rf.idx, rf.symLen, rf.symbol)
	for _, x := range more {
		if len(x) == 0 {
			continue
		}
		got = append(got, x)
	}

	require.Len(t, got, jReal, "all real tail frames delivered after FEC reconstruction (padding filtered)")
	for i := range jReal {
		require.Equal(t, plain[i], got[i], "real tail frame %d intact (FEC-reconstructed where withheld)", i)
	}
}

// TestFECMuxSingleLegNoRepair checks that a single-leg group produces no repairs even with
// FEC negotiated.
func TestFECMuxSingleLegNoRepair(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("fec-singleleg-test")
	send := newRouteMux(log, true)
	send.fecEnabled = true
	send.fecInit()
	send.growLegs(1) // single leg → FEC must not emit repair

	const routeID = routing.RouteID(13)
	for i := range fecDefaultKDefault * 3 {
		_, _, err := send.wrapPayload(routeID, []byte(fmt.Sprintf("f-%02d", i)), uuid.Nil)
		require.NoError(t, err)
	}
	require.Empty(t, send.fecDrainRepairs(), "single-leg group must not emit FEC repair frames")
}
