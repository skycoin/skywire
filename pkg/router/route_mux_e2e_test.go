package router

import (
	"github.com/google/uuid"

	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// These tests run mux reassembly (routeMux, reorder buffer, SACK/retx) alone, checking the
// receiver rebuilds the original stream under reordering and loss.

func newTestMux(t *testing.T) *routeMux {
	t.Helper()
	m := newRouteMux(logging.MustGetLogger("muxtest"), true)
	m.growLegs(2)
	return m
}

// collect drains deliverData's returned payloads into a flat ordered slice.
func collect(dst *[]byte, delivered [][]byte) {
	for _, d := range delivered {
		*dst = append(*dst, d...)
	}
}

func TestMux_InOrderDelivery(t *testing.T) {
	send := newTestMux(t)
	recv := newTestMux(t)

	var got []byte
	for i := range 200 {
		payload := []byte{byte(i)}
		_, seq, err := send.wrapPayload(routing.RouteID(1), payload, uuid.Nil)
		if err != nil {
			t.Fatal(err)
		}
		delivered, _ := recv.deliverData(nil, seq, payload)
		collect(&got, delivered)
	}
	if len(got) != 200 {
		t.Fatalf("in-order: delivered %d/200 bytes — reassembly stalled", len(got))
	}
	for i := range got {
		if got[i] != byte(i) {
			t.Fatalf("in-order: byte %d = %d, want %d", i, got[i], byte(i))
		}
	}
}

// TestMux_InterleavedLegs checks two legs arriving out of order reassemble in order.
func TestMux_InterleavedLegs(t *testing.T) {
	send := newTestMux(t)
	recv := newTestMux(t)

	type pkt struct {
		seq  uint32
		data []byte
	}
	var evens, odds []pkt
	for i := range 200 {
		payload := []byte{byte(i)}
		_, seq, err := send.wrapPayload(routing.RouteID(1), payload, uuid.Nil)
		if err != nil {
			t.Fatal(err)
		}
		if seq%2 == 0 {
			evens = append(evens, pkt{seq, payload})
		} else {
			odds = append(odds, pkt{seq, payload})
		}
	}
	// Deliver in a leg-interleaved order: a batch of evens, then a batch of
	// odds, so each odd seq arrives while its predecessor even is already in.
	var got []byte
	ei, oi := 0, 0
	for ei < len(evens) || oi < len(odds) {
		for b := 0; b < 4 && ei < len(evens); b++ {
			d, _ := recv.deliverData(nil, evens[ei].seq, evens[ei].data)
			collect(&got, d)
			ei++
		}
		for b := 0; b < 4 && oi < len(odds); b++ {
			d, _ := recv.deliverData(nil, odds[oi].seq, odds[oi].data)
			collect(&got, d)
			oi++
		}
	}
	if len(got) != 200 {
		t.Fatalf("interleaved: delivered %d/200 bytes — reorder stalled", len(got))
	}
	for i := range got {
		if got[i] != byte(i) {
			t.Fatalf("interleaved: byte %d = %d, want %d (reorder mis-sequenced)", i, got[i], byte(i))
		}
	}
}

// TestMux_RecoversLostPacketViaRetx checks a lost packet is SACKed, resent from the retx
// buffer and the full stream delivered.
func TestMux_RecoversLostPacketViaRetx(t *testing.T) {
	send := newTestMux(t)
	recv := newTestMux(t)

	// Wrap 20 payloads; drop seq==5 on first pass.
	type pkt struct {
		seq  uint32
		data []byte
	}
	var pkts []pkt
	for i := range 20 {
		payload := []byte{byte(i)}
		_, seq, err := send.wrapPayload(routing.RouteID(1), payload, uuid.Nil)
		if err != nil {
			t.Fatal(err)
		}
		pkts = append(pkts, pkt{seq, payload})
	}

	var got []byte
	const lost = uint32(5)
	for _, p := range pkts {
		if p.seq == lost {
			continue // simulate loss
		}
		d, _ := recv.deliverData(nil, p.seq, p.data)
		collect(&got, d)
	}
	// At this point only seqs 0..4 are deliverable; 6..19 are buffered behind
	// the gap at seq 5. The receiver should report the gap via SACK.
	lastContig, _ := recv.generateSACK()
	if lastContig >= lost {
		t.Fatalf("SACK lastContig=%d did not stop before the lost seq %d", lastContig, lost)
	}

	// Sender must still hold the lost payload for retransmission.
	retx := send.getRetxPayload(lost)
	if retx == nil {
		t.Fatalf("retx buffer dropped lost seq %d — sender cannot recover it", lost)
	}
	// Retransmit it.
	d, _ := recv.deliverData(nil, lost, retx)
	collect(&got, d)

	if len(got) != 20 {
		t.Fatalf("after retx: delivered %d/20 bytes — SACK/retx recovery is broken (this is the live routes>=2 stall)", len(got))
	}
	for i := range got {
		if got[i] != byte(i) {
			t.Fatalf("after retx: byte %d = %d, want %d", i, got[i], byte(i))
		}
	}
}

// Send path with 2 legs where an aux leg is not ready. Sends must fall back to leg 0.

func TestMux_SendDrivingWithUnreadyAuxLeg(t *testing.T) {
	rg, _, conns := createMuxRouteGroup(t, 2)
	defer func() {
		for _, c := range conns {
			c.Close() //nolint:errcheck,gosec
		}
	}()

	// Live scenario: aux leg (index 1) not yet proven-ready by inbound traffic.
	rg.mu.Lock()
	rg.mux.legs[1].ready = false
	rg.mu.Unlock()

	_ = rg.SetWriteDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck
	for i := range 300 {
		n, err := rg.Write([]byte{byte(i)})
		if err != nil {
			t.Fatalf("write %d STALLED/errored with an unready aux leg: %v (send-driving falls over instead of using ready leg 0)", i, err)
		}
		if n != 1 {
			t.Fatalf("write %d: n=%d want 1", i, n)
		}
	}
}

func TestMux_SendDistributesAcrossReadyLegs(t *testing.T) {
	rg, _, conns := createMuxRouteGroup(t, 2) // both legs marked ready by helper
	defer func() {
		for _, c := range conns {
			c.Close() //nolint:errcheck,gosec
		}
	}()

	_ = rg.SetWriteDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck
	for i := range 400 {
		if _, err := rg.Write([]byte{byte(i)}); err != nil {
			t.Fatalf("write %d failed: %v", i, err)
		}
	}
	s0 := rg.mux.legs[0].sentBytes.Load()
	s1 := rg.mux.legs[1].sentBytes.Load()
	if s0 == 0 || s1 == 0 {
		t.Fatalf("traffic not split across both ready legs: leg0=%d leg1=%d (mux funneled to one)", s0, s1)
	}
}
