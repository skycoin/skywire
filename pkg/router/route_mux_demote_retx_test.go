package router

import (
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// capturingTransport is a workingTransport that records every written packet, to check
// which leg a retransmit used.
type capturingTransport struct {
	*workingTransport
	mu      sync.Mutex
	written []routing.Packet
}

func newCapturingTransport() *capturingTransport {
	return &capturingTransport{workingTransport: newWorkingTransport()}
}

func (t *capturingTransport) Write(b []byte) (int, error) {
	n, err := t.workingTransport.Write(b)
	if err == nil {
		cp := make([]byte, len(b))
		copy(cp, b)
		t.mu.Lock()
		t.written = append(t.written, routing.Packet(cp))
		t.mu.Unlock()
	}
	return n, err
}

// dataSeqs returns the sequence numbers of the sequenced DataPackets captured on
// this transport, in write order.
func (t *capturingTransport) dataSeqs() []uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []uint32
	for _, p := range t.written {
		if p.Type() == routing.DataPacket {
			out = append(out, p.SequenceNumber())
		}
	}
	return out
}

// createCapturingMuxRouteGroup is createMuxRouteGroup with SACK/retx on and capturing
// transports.
func createCapturingMuxRouteGroup(t *testing.T) (*RouteGroup, []*capturingTransport) {
	t.Helper()
	const nTransports = 2

	l := logging.NewMasterLogger()
	rt := routing.NewTable(l.PackageLogger("rgt-demote"))

	pk1, _ := cipher.GenerateKeyPair()
	pk2, _ := cipher.GenerateKeyPair()
	desc := routing.NewRouteDescriptor(pk1, pk2, 1, 2)

	rg := NewRouteGroup(DefaultRouteGroupConfig(), rt, desc, l)
	rg.mux = newRouteMux(l.PackageLogger("mux-demote"), true) // SACK/retx ON

	mts := make([]*transport.ManagedTransport, 0, nTransports)
	conns := make([]*capturingTransport, 0, nTransports)
	fwds := make([]routing.Rule, 0, nTransports)
	rvss := make([]routing.Rule, 0, nTransports)

	for i := range nTransports {
		tpID := uuid.New()
		fwd := routing.ForwardRule(DefaultRouteKeepAlive, routing.RouteID(i+1), routing.RouteID(i+100), tpID, pk2, pk1, 1, 2) //nolint:gosec
		rvs := routing.ConsumeRule(DefaultRouteKeepAlive, routing.RouteID(i+100), pk1, pk2, 2, 1)                             //nolint:gosec
		rt.SaveRule(fwd)                                                                                                      //nolint:errcheck,gosec
		rt.SaveRule(rvs)                                                                                                      //nolint:errcheck,gosec

		conn := newCapturingTransport()
		mt := transport.NewManagedTransportForTest(conn)
		mt.Entry = transport.Entry{ID: tpID, Type: "test"}

		mts = append(mts, mt)
		conns = append(conns, conn)
		fwds = append(fwds, fwd)
		rvss = append(rvss, rvs)
	}

	rg.mu.Lock()
	setTestLegs(rg, mts, fwds, rvss)
	rg.mux.rebuildWeights(tpLegs(mts))
	rg.mux.growLegs(len(mts))
	for i := range mts {
		rg.mux.markLegReady(i)
	}
	rg.mu.Unlock()

	return rg, conns
}

// demoteHook is a one-shot RotationHook that demotes a fixed set of leg indices
// to warm standby on its next tick.
type demoteHook struct{ demote []int }

func (h demoteHook) OnTick(_ DialInfo, _ []LegInfo) RotationAction {
	return RotationAction{DemoteToStandby: h.demote}
}

// TestMuxDemoteFlushesInFlightSeqs checks a demoted leg's unacked sequences are resent on an
// active leg at once, and only those.
func TestMuxDemoteFlushesInFlightSeqs(t *testing.T) {
	rg, conns := createCapturingMuxRouteGroup(t)

	// Tags are transport UUIDs, stable across compaction. Leg index tags went stale.
	leg0ID := rg.legs[0].tp.Entry.ID
	leg1ID := rg.legs[1].tp.Entry.ID

	// Sequences in flight ON LEG 1's transport (the leg about to be demoted) —
	// these are stranded by the demote and must be flushed.
	const nPkts = 32
	want := make([]uint32, 0, nPkts)
	for i := range nPkts {
		_, seq, err := rg.mux.wrapPayload(routing.RouteID(2), []byte{byte(i), 0xAA, 0xBB}, leg1ID)
		if err != nil {
			t.Fatalf("wrapPayload: %v", err)
		}
		want = append(want, seq)
	}
	// Sequences in flight on LEG 0's transport (stays active) — NOT stranded;
	// the narrowed flush must leave them to the normal SACK path.
	const nActive = 8
	activeSeqs := make(map[uint32]bool, nActive)
	for i := range nActive {
		_, seq, err := rg.mux.wrapPayload(routing.RouteID(2), []byte{0xCC, byte(i)}, leg0ID)
		if err != nil {
			t.Fatalf("wrapPayload(leg0): %v", err)
		}
		activeSeqs[seq] = true
	}
	if got := rg.mux.retxBuf.Len(); got != nPkts+nActive {
		t.Fatalf("retxBuf holds %d unACKed seqs, want %d", got, nPkts+nActive)
	}

	// Demote leg 1 to warm standby via the real rotation apply path.
	rg.rotationHook = demoteHook{demote: []int{1}}
	rg.rotationServiceFn(0)

	if !rg.mux.isLegStandby(1) {
		t.Fatal("leg 1 should be on standby after demote")
	}

	// The demoted leg (1) must carry NONE of the flush — it is parked.
	if got := conns[1].dataSeqs(); len(got) != 0 {
		t.Errorf("demoted leg 1 carried %d resent DataPackets, want 0 (%v)", len(got), got)
	}

	// Leg 0 must get every demoted-leg sequence, ascending, and none of its own.
	got := conns[0].dataSeqs()
	if len(got) != len(want) {
		t.Fatalf("active leg 0 resent %d seqs, want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("resend[%d] = seq %d, want %d (demoted-leg window: got %v want %v)",
				i, got[i], want[i], got, want)
		}
		if activeSeqs[got[i]] {
			t.Fatalf("resend included seq %d which rides the ACTIVE leg — flush not narrowed", got[i])
		}
	}
}

// TestMuxDemoteFlushNoActiveLegIsSafe checks demoting with no other active leg is a no-op,
// not a panic or wedge.
func TestMuxDemoteFlushNoActiveLegIsSafe(t *testing.T) {
	rg, conns := createCapturingMuxRouteGroup(t)

	for i := range 8 {
		if _, _, err := rg.mux.wrapPayload(routing.RouteID(2), []byte{byte(i)}, uuid.Nil); err != nil {
			t.Fatalf("wrapPayload: %v", err)
		}
	}

	// Force leg 0 not-ready so no active send leg remains once leg 1 is demoted.
	rg.mux.legMu.Lock()
	rg.mux.legs[0].ready = false
	rg.mux.legMu.Unlock()

	rg.rotationHook = demoteHook{demote: []int{1}}
	rg.rotationServiceFn(0) // must not panic

	if n := len(conns[0].dataSeqs()) + len(conns[1].dataSeqs()); n != 0 {
		t.Errorf("no-active-leg demote resent %d packets, want 0 (safe no-op)", n)
	}
}
