// Package router pkg/router/harness_emu_test.go c2-net-routing
//
// Emulated multipath testbed of two real RouteGroups joined by shaped legs, with no root or
// deployment. See docs/design/emulated-testbed.md.
package router

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/rand"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/emu"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// emuLegSpec is one leg of the emulated group.
type emuLegSpec struct {
	// Name labels the leg in the summary table.
	Name string
	// Up shapes initiator->acceptor frames (the client's upload), Down
	// shapes acceptor->initiator (the download).
	Up, Down emu.LinkConfig
	// LatencyMs is the first-hop RTT both ends report, the ECF/BDP anchor. Normally set it to
	// Up.Delay + Down.Delay.
	LatencyMs float64
	// Direct marks a one-hop leg: its transport's remote is the peer
	// endpoint, not an intermediary. Only meaningful with Directional.
	Direct bool
}

// emuOpts configures a rig. The zero value is a plain SACK mux — what a
// two-leg group negotiates today.
type emuOpts struct {
	Legs []emuLegSpec
	// Directional negotiates CapUniDir (upload confined to one leg,
	// download spread over the multihop legs).
	Directional bool
	// HolRetx negotiates CapHOLRetx (proactive frontier retransmit).
	HolRetx bool
	// LegState negotiates CapLegState (park/promote mirrored to the peer).
	LegState bool
	// LegRehome negotiates CapLegRehome (a standby group's whole chain can be
	// adopted as one of this group's mux legs in place — leg_rehome.go).
	LegRehome bool
	// SrcPort and DstPort default to 1 and 2. A second rig between the same ends needs its own
	// pair.
	SrcPort, DstPort routing.Port
	// RidBase offsets every route ID this rig reserves, so a second rig sharing
	// an end's routing table does not collide with the first.
	RidBase int
	// Shared makes this rig use another rig's tables and dispatch by rule, so a chain can move
	// between their groups.
	Shared *emuShared
	// Liveness starts the leg liveness and data-progress loops. It is off by default because
	// they take tens of seconds to rule.
	Liveness bool
	// ReadChBufSize overrides the route groups' read channel depth.
	ReadChBufSize int
	// DropTypes makes both ends discard these packet types, like an older relay that does not
	// know them.
	DropTypes []routing.PacketType
}

// emuEnd is one side of the rig.
type emuEnd struct {
	rg    *RouteGroup
	rt    routing.Table
	host  *emuHost
	conns []*emu.Conn
	tps   []*transport.ManagedTransport
}

// emuHost is one visor's packet dispatch by rule, needed because a re-homed chain is no
// longer found by its conn. It is also the exit's legRehomeHost.
type emuHost struct {
	mu     sync.Mutex
	rt     routing.Table
	groups map[routing.RouteDescriptor]*RouteGroup
}

func newEmuHost(rt routing.Table) *emuHost {
	return &emuHost{rt: rt, groups: make(map[routing.RouteDescriptor]*RouteGroup)}
}

func (h *emuHost) register(rg *RouteGroup) {
	h.mu.Lock()
	h.groups[rg.desc] = rg
	h.mu.Unlock()
}

// rehomeGroupFor implements legRehomeHost.
func (h *emuHost) rehomeGroupFor(desc routing.RouteDescriptor) *RouteGroup {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.groups[desc]
}

// emuGroupPacket hands pkt to rg and holds a close as router.handleClosePacket does.
func emuGroupPacket(rg *RouteGroup, pkt routing.Packet) error {
	if pkt.Type() == routing.ClosePacket && rg.closeHoldStart(pkt.RouteID(), func() {
		_ = rg.handlePacket(pkt) //nolint:errcheck // as below
	}) {
		return nil
	}
	return rg.handlePacket(pkt)
}

// dispatch routes one frame the way the router does: rule by route ID,
// descriptor from the rule, group from the descriptor.
func (h *emuHost) dispatch(pkt routing.Packet) {
	rule, err := h.rt.Rule(pkt.RouteID())
	if err != nil || rule == nil {
		return
	}
	if t := rule.Type(); t != routing.RuleReverse && t != routing.RuleForward {
		return
	}
	if rg := h.rehomeGroupFor(rule.RouteDescriptor()); rg != nil {
		_ = emuGroupPacket(rg, pkt) //nolint:errcheck // a dropped packet is the SACK layer's problem
	}
}

// emuShared is the pair of per-end hosts two rigs between the same two visors
// share. Build one with newEmuShared and pass it to both rigs' emuOpts.
type emuShared struct {
	A, B *emuHost
}

// newEmuShared builds the two hosts (one per end) a rig set shares.
func newEmuShared(ml *logging.MasterLogger) *emuShared {
	return &emuShared{
		A: newEmuHost(routing.NewTable(ml.PackageLogger("emu-rt-a"))),
		B: newEmuHost(routing.NewTable(ml.PackageLogger("emu-rt-b"))),
	}
}

// emuRig is a running two-endpoint emulated group, with Transfer, Leg cut and restore, and
// Summary.
type emuRig struct {
	t    *testing.T
	A    *emuEnd // initiator — the client, the upload sender
	B    *emuEnd // acceptor  — the exit, the download sender
	legs []emuLegSpec
	ids  []uuid.UUID

	rulingMu sync.Mutex
	rulings  []string

	stop   chan struct{}
	closed sync.Once

	inflight  atomic.Pointer[emuTransfer]
	sendingUp atomic.Bool

	// dropTypes are the packet types both ends discard on arrival (emuOpts).
	dropTypes []routing.PacketType
}

// emuLeg addresses one leg's two directions.
type emuLeg struct {
	rig *emuRig
	idx int
}

// Leg returns a handle on leg i.
func (r *emuRig) Leg(i int) *emuLeg { return &emuLeg{rig: r, idx: i} }

// CutUp black-holes the initiator->acceptor direction of the leg.
func (l *emuLeg) CutUp() { l.rig.A.conns[l.idx].Egress().Cut() }

// CutDown black-holes the acceptor->initiator direction of the leg.
func (l *emuLeg) CutDown() { l.rig.B.conns[l.idx].Egress().Cut() }

// Cut black-holes both directions — the whole leg goes away.
func (l *emuLeg) Cut() { l.CutUp(); l.CutDown() }

// RemoveTransport is like `skywire cli tp rm`, closing both ends and firing the close hook.
// Cut instead leaves the socket open.
func (l *emuLeg) RemoveTransport() {
	l.Cut()
	l.rig.A.tps[l.idx].CloseForTest()
	l.rig.B.tps[l.idx].CloseForTest()
	id := l.rig.ids[l.idx]
	l.rig.A.rg.handleTransportClosed(id)
	l.rig.B.rg.handleTransportClosed(id)
}

// LegsOn is how many legs the given end still holds.
func (r *emuRig) LegsOn(initiator bool) int {
	a, b := r.AddedLegs()
	if initiator {
		return a
	}
	return b
}

// Restore lifts a Cut on both directions.
func (l *emuLeg) Restore() {
	l.rig.A.conns[l.idx].Egress().Restore()
	l.rig.B.conns[l.idx].Egress().Restore()
}

// WireBytes is everything both directions put on this leg.
func (l *emuLeg) WireBytes() uint64 {
	return l.rig.A.conns[l.idx].Egress().Stats().SentBytes +
		l.rig.B.conns[l.idx].Egress().Stats().SentBytes
}

const (
	emuRidAFwd = 1000 // A's forward rules  (key)
	emuRidACon = 2000 // A's consume rules  (key) — B forwards to these
	emuRidBFwd = 3000 // B's forward rules  (key)
	emuRidBCon = 4000 // B's consume rules  (key) — A forwards to these
)

// newEmuRig builds both route groups, the legs and the packet readers, torn down by
// t.Cleanup.
func newEmuRig(t *testing.T, opts emuOpts) *emuRig {
	t.Helper()
	// Skip on Windows, whose coarse timers run the emulated link far below its rate.
	if runtime.GOOS == "windows" {
		t.Skip("emulated-link pacing needs sub-millisecond timers; the windows runtime's are interrupt-period bound")
	}
	if len(opts.Legs) == 0 {
		t.Fatal("emu rig needs at least one leg")
	}

	dst, src, hopA, hopB, hopC := endpointsForTest(t)
	hops := []cipher.PubKey{hopA, hopB, hopC}

	ml := logging.NewMasterLogger()
	ml.SetLevel(logging.PanicLevel)

	cfg := DefaultRouteGroupConfig()
	if opts.ReadChBufSize > 0 {
		cfg.ReadChBufSize = opts.ReadChBufSize
	}

	rig := &emuRig{t: t, legs: opts.Legs, stop: make(chan struct{}), dropTypes: opts.DropTypes}

	// A is the INITIATOR (src), B the ACCEPTOR (dst).
	srcPort, dstPort := opts.SrcPort, opts.DstPort
	if srcPort == 0 {
		srcPort = 1
	}
	if dstPort == 0 {
		dstPort = 2
	}
	var hostA, hostB *emuHost
	if opts.Shared != nil {
		hostA, hostB = opts.Shared.A, opts.Shared.B
	}
	rtA, rtB := routing.NewTable(ml.PackageLogger("emu-rt-a")), routing.NewTable(ml.PackageLogger("emu-rt-b"))
	if hostA != nil {
		rtA, rtB = hostA.rt, hostB.rt
	}
	rgA := NewRouteGroup(cfg, rtA, routing.NewRouteDescriptor(src, dst, srcPort, dstPort), ml)
	rgB := NewRouteGroup(cfg, rtB, routing.NewRouteDescriptor(dst, src, dstPort, srcPort), ml)
	rgA.initiator = true
	rgB.initiator = false
	rgA.muxEvents = &muxEventRing{}
	rgB.muxEvents = &muxEventRing{}
	if hostA != nil {
		rgA.rehomeHost, rgB.rehomeHost = hostA, hostB
		hostA.register(rgA)
		hostB.register(rgB)
	}

	rig.A = &emuEnd{rg: rgA, rt: rtA, host: hostA}
	rig.B = &emuEnd{rg: rgB, rt: rtB, host: hostB}

	var fwdA, rvsA, fwdB, rvsB []routing.Rule
	for i, spec := range opts.Legs {
		tpID := uuid.New()
		rig.ids = append(rig.ids, tpID)

		name := spec.Name
		if name == "" {
			name = fmt.Sprintf("leg%d", i)
		}
		// Seeds default to the leg index so two legs configured alike still
		// drop different frames, and a rerun drops the same ones.
		up, down := spec.Up, spec.Down
		if up.Seed == 0 {
			up.Seed = int64(i)*2 + 1
		}
		if down.Seed == 0 {
			down.Seed = int64(i)*2 + 2
		}
		connA, connB := emu.NewPair(emu.PairConfig{
			Name: name, AtoB: up, BtoA: down, APK: src, BPK: dst, Type: "emu",
		})

		mtA := transport.NewManagedTransportForTest(connA)
		mtA.Entry = transport.Entry{ID: tpID, Type: "emu"}
		mtB := transport.NewManagedTransportForTest(connB)
		mtB.Entry = transport.Entry{ID: tpID, Type: "emu"}
		if spec.LatencyMs > 0 {
			mtA.SetLatency(spec.LatencyMs)
			mtB.SetLatency(spec.LatencyMs)
		}
		// Directness: a DIRECT leg's transport remote is the peer endpoint;
		// a multihop leg's is an intermediary.
		if spec.Direct {
			setRemoteForTest(mtA, dst)
			setRemoteForTest(mtB, src)
		} else {
			hop := hops[i%len(hops)]
			setRemoteForTest(mtA, hop)
			setRemoteForTest(mtB, hop)
		}

		rb := opts.RidBase
		aFwd := routing.ForwardRule(DefaultRouteKeepAlive, routing.RouteID(emuRidAFwd+rb+i), routing.RouteID(emuRidBCon+rb+i), tpID, src, dst, srcPort, dstPort) //nolint:gosec
		aRvs := routing.ConsumeRule(DefaultRouteKeepAlive, routing.RouteID(emuRidACon+rb+i), src, dst, srcPort, dstPort)                                         //nolint:gosec
		bFwd := routing.ForwardRule(DefaultRouteKeepAlive, routing.RouteID(emuRidBFwd+rb+i), routing.RouteID(emuRidACon+rb+i), tpID, dst, src, dstPort, srcPort) //nolint:gosec
		bRvs := routing.ConsumeRule(DefaultRouteKeepAlive, routing.RouteID(emuRidBCon+rb+i), dst, src, dstPort, srcPort)                                         //nolint:gosec
		for _, r := range []struct {
			rt routing.Table
			ru routing.Rule
		}{{rtA, aFwd}, {rtA, aRvs}, {rtB, bFwd}, {rtB, bRvs}} {
			if err := r.rt.SaveRule(r.ru); err != nil {
				t.Fatalf("save rule: %v", err)
			}
		}
		fwdA, rvsA = append(fwdA, aFwd), append(rvsA, aRvs)
		fwdB, rvsB = append(fwdB, bFwd), append(rvsB, bRvs)

		rig.A.conns = append(rig.A.conns, connA)
		rig.B.conns = append(rig.B.conns, connB)
		rig.A.tps = append(rig.A.tps, mtA)
		rig.B.tps = append(rig.B.tps, mtB)
	}

	rig.wireEnd(rig.A, fwdA, rvsA, opts, true, dst, src)
	rig.wireEnd(rig.B, fwdB, rvsB, opts, false, dst, src)

	// Reader goroutines: every frame a leg delivers goes to that end's
	// packet intake, exactly as the transport manager's read loop does.
	for i := range opts.Legs {
		go rig.serveLeg(rig.A, i)
		go rig.serveLeg(rig.B, i)
	}

	t.Cleanup(rig.Close)
	return rig
}

// wireEnd installs one end's rules, mux and service loops.
func (r *emuRig) wireEnd(e *emuEnd, fwd, rvs []routing.Rule, opts emuOpts, initiator bool, dst, src cipher.PubKey) {
	rg := e.rg
	m := newRouteMux(rg.logger, true) // SACK: CapSACK is advertised on every mux
	m.holRetxEnabled = opts.HolRetx
	m.legStateEnabled = opts.LegState
	m.legRehomeEnabled = opts.LegRehome

	rg.mu.Lock()
	rg.mux = m
	setTestLegs(rg, e.tps, fwd, rvs)
	rg.encrypt = false
	m.growLegs(len(e.tps))
	// Both ends' legs are established before the first byte, as they are
	// after a completed handshake on every leg.
	for i := range e.tps {
		m.markLegReady(i)
	}
	m.rebuildWeights(rg.legs)
	rg.mu.Unlock()

	m.SetForwardRehomeFn(rg.noteForwardRehome)
	m.SetForwardFanoutFn(rg.noteForwardFanout)
	m.SetLegProbeRulingFn(func(idx, legs int, tp *transport.ManagedTransport, probeOnly bool, reason string) {
		rg.noteLegProbeRuling(idx, legs, tp, probeOnly, reason)
		side := "acceptor"
		if initiator {
			side = "initiator"
		}
		r.rulingMu.Lock()
		r.rulings = append(r.rulings, fmt.Sprintf("%s leg %d probe_only=%v (%s)", side, idx, probeOnly, reason))
		r.rulingMu.Unlock()
	})
	if opts.Directional {
		m.setDirectional(initiator, dst, src)
	}

	// Only data-plane loops. Keep-alive is left out and liveness is opt-in.
	handshakeSkip(rg)
	go rg.servicePacketLoop("sack", rg.cfg.KeepAliveInterval/2, rg.sackServiceFn, nil)
	go rg.serviceKnobLoop("tlp", routersettings.TLPCheckInterval, rg.tlpServiceFn)
	go rg.serviceKnobLoop("send-window", routersettings.SendWindowRefreshInterval, rg.windowServiceFn)
	go rg.serviceKnobLoop("reorder-stall", routersettings.ReorderStallInterval, rg.reorderStallServiceFn)
	if opts.Liveness {
		go rg.serviceKnobLoop("leg-liveness", routersettings.LegLivenessInterval, rg.legLivenessServiceFn)
		go rg.serviceKnobLoop("leg-dataprogress", routersettings.LegDataProgressInterval, rg.legDataProgressServiceFn)
	}
}

// serveLeg is one end's read loop for one leg.
func (r *emuRig) serveLeg(e *emuEnd, i int) {
	conn := e.conns[i]
	buf := make([]byte, 1<<16+routing.PacketHeaderSize)
	for {
		select {
		case <-r.stop:
			return
		default:
		}
		if err := conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
			return
		}
		n, err := conn.Read(buf)
		if err != nil {
			if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
				continue
			}
			return
		}
		if n < routing.PacketHeaderSize {
			continue
		}
		pkt := make(routing.Packet, n)
		copy(pkt, buf[:n])
		// An old relay on the path silently discards a packet TYPE it never
		// learned (emuOpts.DropTypes). Nothing answers, nothing logs.
		if r.dropped(pkt.Type()) {
			continue
		}
		// With a shared host, dispatch by rule so re-homed frames reach the owning group.
		if e.host != nil {
			e.host.dispatch(pkt)
			continue
		}
		_ = emuGroupPacket(e.rg, pkt) //nolint:errcheck // a dropped packet is the SACK layer's problem
	}
}

// Close stops the rig.
func (r *emuRig) Close() {
	r.closed.Do(func() {
		close(r.stop)
		for i := range r.A.conns {
			_ = r.A.conns[i].Close() //nolint:errcheck
			_ = r.B.conns[i].Close() //nolint:errcheck
		}
		// Mark both ends remote-closed first, or Close waits out timeouts on a dead wire.
		r.A.rg.setRemoteClosed()
		r.B.rg.setRemoteClosed()
		_ = r.A.rg.Close() //nolint:errcheck
		_ = r.B.rg.Close() //nolint:errcheck
		for i := range r.A.tps {
			r.A.tps[i].CloseForTest()
			r.B.tps[i].CloseForTest()
		}
	})
}

// emuDir names a transfer direction.
type emuDir string

const (
	// emuDown is the acceptor (exit) sending to the initiator (client).
	emuDown emuDir = "down"
	// emuUp is the initiator (client) sending to the acceptor (exit).
	emuUp emuDir = "up"
)

// emuTransfer is one streaming transfer's result before it is folded into a
// Summary.
type emuTransfer struct {
	Bytes    int64
	Got      int64
	Elapsed  time.Duration
	TTFB     time.Duration
	HashOK   bool
	Err      error
	FirstAt  time.Time
	StartAt  time.Time
	progress atomic.Int64
}

// Transfer streams n bytes in dir and waits for them or the deadline. Offset stamps in the
// payload show where order broke.
func (r *emuRig) Transfer(dir emuDir, n int64, timeout time.Duration) *emuTransfer {
	r.t.Helper()
	sender, receiver := r.B.rg, r.A.rg
	if dir == emuUp {
		sender, receiver = r.A.rg, r.B.rg
	}
	payload := emuPayload(n)
	want := sha256.Sum256(payload)

	res := &emuTransfer{Bytes: n, StartAt: time.Now()}
	r.inflight.Store(res)
	r.sendingUp.Store(dir == emuUp)
	_ = sender.SetWriteDeadline(time.Now().Add(timeout))  //nolint:errcheck
	_ = receiver.SetReadDeadline(time.Now().Add(timeout)) //nolint:errcheck

	done := make(chan struct{})
	got := make([]byte, 0, n)
	go func() {
		defer close(done)
		buf := make([]byte, 64*1024)
		for int64(len(got)) < n {
			rn, err := receiver.Read(buf)
			if rn > 0 {
				if res.FirstAt.IsZero() {
					res.FirstAt = time.Now()
				}
				got = append(got, buf[:rn]...)
				res.progress.Store(int64(len(got)))
			}
			if err != nil {
				if res.Err == nil {
					res.Err = err
				}
				return
			}
		}
	}()

	// Write in application-sized chunks so the send path segments them the
	// way a proxy stream does.
	const chunk = 256 * 1024
	go func() {
		for off := int64(0); off < n; off += chunk {
			end := min(off+chunk, n)
			if _, err := sender.Write(payload[off:end]); err != nil {
				if res.Err == nil {
					res.Err = err
				}
				return
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(timeout):
		if res.Err == nil {
			res.Err = fmt.Errorf("transfer timed out after %v with %d/%d bytes", timeout, res.progress.Load(), n)
		}
	}
	res.Elapsed = time.Since(res.StartAt)
	res.Got = int64(len(got))
	if !res.FirstAt.IsZero() {
		res.TTFB = res.FirstAt.Sub(res.StartAt)
	}
	res.HashOK = res.Got == n && sha256.Sum256(got) == want
	if res.HashOK {
		res.HashOK = bytes.Equal(got, payload)
	}
	return res
}

// ProgressBytes is how many application bytes the receiver has taken so far.
func (x *emuTransfer) ProgressBytes() int64 { return x.progress.Load() }

// emuPayload builds a deterministic n-byte stream with position markers.
func emuPayload(n int64) []byte {
	b := make([]byte, n)
	rnd := rand.New(rand.NewSource(0xC0FFEE)) //nolint:gosec // G404: test fixture, not cryptography
	_, _ = rnd.Read(b)                        //nolint:errcheck
	for off := int64(0); off+4 <= n; off += 64 {
		binary.BigEndian.PutUint32(b[off:off+4], uint32(off)) //nolint:gosec
	}
	return b
}

// Summary folds the rig's counters and a transfer's result into the report
// row every scenario prints. sender is the side that sent the bytes.
func (r *emuRig) Summary(name string, dir emuDir, x *emuTransfer) emu.Summary {
	sender, recv := r.B, r.A
	if dir == emuUp {
		sender, recv = r.A, r.B
	}
	s := emu.Summary{
		Name: name, Dir: string(dir), Bytes: x.Bytes, Got: x.Got,
		Elapsed: x.Elapsed, HashOK: x.HashOK, TTFB: x.TTFB,
	}
	for i := range r.legs {
		s.WireBytes += r.Leg(i).WireBytes()
	}

	sm := sender.rg.mux
	rm := recv.rg.mux
	sender.rg.mu.Lock()
	sendLegs := sm.snapshotLegs()
	sender.rg.mu.Unlock()
	recv.rg.mu.Lock()
	recvLegs := rm.snapshotLegs()
	recv.rg.mu.Unlock()

	for i := range r.legs {
		nm := r.legs[i].Name
		if nm == "" {
			nm = fmt.Sprintf("leg%d", i)
		}
		l := emu.LegShare{Index: i, Name: nm, RttMs: r.legs[i].LatencyMs}
		if i < len(sendLegs) {
			l.SentBytes = sendLegs[i].SentBytes
			l.Retransmits = sendLegs[i].Retransmits
			s.Retransmits += sendLegs[i].Retransmits
		}
		if i < len(recvLegs) {
			l.RecvBytes = recvLegs[i].RecvBytes
			l.PayloadBytes = recvLegs[i].PayloadBytes
		}
		l.ProbeOnly = sm.legProbeExhausted(i)
		l.Standby = sm.isLegStandby(i)
		s.Legs = append(s.Legs, l)
	}
	s.ReorderDrops = rm.reorderDrops.Load()
	s.SendWindowWaits = sm.sendWindowWaits.Load()
	s.SacksSent = rm.sacksSent.Load()
	s.SacksRecv = sm.sacksRecv.Load()
	if x.Err != nil {
		s.Notes = append(s.Notes, "error: "+x.Err.Error())
	}

	r.rulingMu.Lock()
	s.Events = append(s.Events, r.rulings...)
	r.rulingMu.Unlock()
	for _, e := range sender.rg.muxEvents.snapshot() {
		s.Events = append(s.Events, fmt.Sprintf("sender %s leg=%d %s", e.Event, e.LegIndex, e.Reason))
	}
	return s
}

// AddedLegs is how many legs each end holds now — a rebuild during a
// scenario would move it.
func (r *emuRig) AddedLegs() (a, b int) {
	r.A.rg.mu.Lock()
	a = len(r.A.rg.legs)
	r.A.rg.mu.Unlock()
	r.B.rg.mu.Lock()
	b = len(r.B.rg.legs)
	r.B.rg.mu.Unlock()
	return a, b
}

// Progress is how many application bytes the transfer currently running has
// delivered — the hook a scenario uses to act mid-transfer.
func (r *emuRig) Progress() int64 {
	if x := r.inflight.Load(); x != nil {
		return x.ProgressBytes()
	}
	return 0
}

// downProgress is Progress, named for the scenarios that only ever run a
// download.
func (r *emuRig) downProgress() int64 { return r.Progress() }

// busiestSendLeg is the index of the leg carrying the most bytes on the side
// that is currently sending, or -1 before anything has moved.
func (r *emuRig) busiestSendLeg() int {
	end := r.B
	if r.sendingUp.Load() {
		end = r.A
	}
	end.rg.mu.Lock()
	legs := end.rg.mux.snapshotLegs()
	end.rg.mu.Unlock()
	best, bestBytes := -1, uint64(0)
	for i := range legs {
		if legs[i].SentBytes > bestBytes {
			best, bestBytes = i, legs[i].SentBytes
		}
	}
	return best
}

// legBases renders one end's per-leg ECF delay and goodput readings, to explain why a ruling
// fired or not.
func (r *emuRig) legBases(e *emuEnd) string {
	m := e.rg.mux
	m.legMu.RLock()
	defer m.legMu.RUnlock()
	var b strings.Builder
	b.WriteString("bases[")
	for i, lc := range m.legs {
		if lc == nil {
			continue
		}
		if i > 0 {
			b.WriteString(" ")
		}
		fmt.Fprintf(&b, "%d: delay=%.0fms deliv=%.0fB/s", i, lc.ecfRttMs, lc.ecfDelivBps)
	}
	b.WriteString("]")
	return b.String()
}

// legSentBytes is one end's per-leg SENT byte counters — the counters a
// scenario diffs across a transfer to say which leg carried it.
func (r *emuRig) legSentBytes(e *emuEnd) []uint64 {
	e.rg.mu.Lock()
	legs := e.rg.mux.snapshotLegs()
	e.rg.mu.Unlock()
	out := make([]uint64, len(legs))
	for i := range legs {
		out[i] = legs[i].SentBytes
	}
	return out
}

// splitGroupPort implements legSplitHost, taking the lowest free port so failures stay
// readable.
func (h *emuHost) splitGroupPort(base routing.RouteDescriptor) (routing.Port, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for p := routing.Port(100); p < 200; p++ {
		if _, ok := h.groups[routing.NewRouteDescriptor(base.SrcPK(), base.DstPK(), p, base.DstPort())]; !ok {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free port for a split-out group of %s", base.String())
}

// registerSplitGroup implements legSplitHost.
func (h *emuHost) registerSplitGroup(rg *RouteGroup) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.groups[rg.desc]; ok {
		return fmt.Errorf("a group already holds %s", rg.desc.String())
	}
	h.groups[rg.desc] = rg
	return nil
}

// singleLegGroupOn finds the registered group holding exactly the transport tpID.
func (h *emuHost) singleLegGroupOn(tpID uuid.UUID) *RouteGroup {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, rg := range h.groups {
		if rg == nil || rg.isClosed() {
			continue
		}
		rg.mu.Lock()
		hit := len(rg.legs) == 1 && rg.legs[0].tp != nil && rg.legs[0].tp.Entry.ID == tpID
		rg.mu.Unlock()
		if hit {
			return rg
		}
	}
	return nil
}

// dropped reports whether this rig's simulated old relay discards the type.
func (r *emuRig) dropped(t routing.PacketType) bool {
	return slices.Contains(r.dropTypes, t)
}
