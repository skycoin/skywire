package skysocks

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/0magnet/yamux"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

// newClosingPeerSession is newTestSession whose peer closes its end on FIN, so
// NumStreams() returns to 0, which the drain rule is judged on.
func newClosingPeerSession(t *testing.T) *yamux.Session {
	t.Helper()
	a, b := net.Pipe()
	ssess, err := yamux.Server(b, yamux.DefaultConfig())
	require.NoError(t, err)
	go func() {
		for {
			st, e := ssess.Accept()
			if e != nil {
				return
			}
			go func() {
				_, _ = io.Copy(io.Discard, st) //nolint:errcheck
				_ = st.Close()                 //nolint:errcheck
			}()
		}
	}()
	csess, err := yamux.Client(a, yamux.DefaultConfig())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = csess.Close() //nolint:errcheck
		_ = ssess.Close() //nolint:errcheck
		_ = a.Close()     //nolint:errcheck
		_ = b.Close()     //nolint:errcheck
	})
	return csess
}

// promoterClient builds a client with one active and one standby tunnel at the given
// minimum RTTs, each with a distinct local port.
func promoterClient(t *testing.T, activeRTT, standbyRTT float64) (*Client, *yamux.Session, *yamux.Session, func()) {
	t.Helper()
	c := &Client{closeC: make(chan struct{}), streams: map[streamKey]streamMeta{}}
	c.recvStamp = map[*yamux.Session]*tunnelMeter{}
	c.standby = map[*yamux.Session]bool{}
	now := time.Now()

	mk := func(rtt float64, port routing.Port, standby bool) *yamux.Session {
		s := newClosingPeerSession(t)
		m := new(tunnelMeter)
		m.port = port
		m.rttMs = rtt
		m.rttWin.push(rtt, now)
		m.stamp.Store(now.UnixNano())
		c.sessions = append(c.sessions, s)
		c.recvStamp[s] = m
		if standby {
			c.standby[s] = true
		}
		return s
	}
	active := mk(activeRTT, 1000, false)
	standby := mk(standbyRTT, 1001, true)
	c.SetTunnelTarget(1)
	return c, active, standby, func() {}
}

// backdatePromoteClock pretends the current candidate has qualified for d, so
// a test can reach the hold without sleeping through it.
func backdatePromoteClock(c *Client, d time.Duration) {
	c.sessionsMu.Lock()
	for k := range c.promoteSince {
		c.promoteSince[k] = time.Now().Add(-d)
	}
	c.sessionsMu.Unlock()
}

// An advantage below tunnelPromoteMargin is noise, and no number of ticks makes it a swap.
func TestPromoter_SmallAdvantageNeverSwaps(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 100, 85) // 1.18x
	defer cleanup()

	for range 10 {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
	}
	require.True(t, c.Standby(standby), "1.18x is inside the margin")
	require.False(t, c.Standby(active))
}

// ...and an advantage that clears the margin still has to LAST: the hold is
// what stopped the leg-level flap of #4968.
func TestPromoter_ClearAdvantageSwapsOnlyAfterTheHold(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 200, 40) // 5x
	defer cleanup()

	c.maybePromote()
	require.True(t, c.Standby(standby), "the first qualifying tick only starts the clock")
	c.maybePromote()
	require.True(t, c.Standby(standby), "still inside the hold")

	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	require.False(t, c.Standby(standby), "held for the whole window; swap")
	require.True(t, c.Standby(active), "and the tunnel it beat is parked, not dropped")
	require.Equal(t, 1, c.activeLiveCount(), "the active width is unchanged — this is a swap, not a widening")
}

// An advantage that lapses starts over. Without this a candidate that
// qualified once an hour ago would swap in on its next lucky tick.
func TestPromoter_LapsedAdvantageResetsTheHold(t *testing.T) {
	c, _, standby, cleanup := promoterClient(t, 200, 40)
	defer cleanup()

	c.maybePromote() // clock starts
	c.sessionsMu.Lock()
	require.Len(t, c.promoteSince, 1)
	// The standby's advantage evaporates: its good samples age out of the
	// window and what is left is worse than the active tunnel's.
	c.recvStamp[standby].rttWin = tunnelRTTWindow{}
	c.recvStamp[standby].rttWin.push(500, time.Now())
	c.sessionsMu.Unlock()

	c.maybePromote()
	c.sessionsMu.Lock()
	require.Empty(t, c.promoteSince, "the clock is dropped the moment the advantage lapses")
	c.sessionsMu.Unlock()
	require.True(t, c.Standby(standby))
}

// A tunnel just parked cannot be promoted again within tunnelParkMinHold.
func TestPromoter_ParkHoldKeepsAJustParkedTunnelOut(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 200, 40)
	defer cleanup()

	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	require.False(t, c.Standby(standby), "the swap happened")
	require.True(t, c.Standby(active))

	// Now make the PARKED tunnel look much better and ask again: the hold
	// keeps it out however good it looks.
	c.sessionsMu.Lock()
	c.recvStamp[active].rttWin.push(5, time.Now())
	c.sessionsMu.Unlock()
	for range 10 {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
	}
	require.True(t, c.Standby(active), "inside tunnelParkMinHold a parked tunnel is not a candidate")

	// Past the hold it is a candidate again.
	c.sessionsMu.Lock()
	c.parkedAt[active] = time.Now().Add(-2 * tunnelParkMinHold)
	c.sessionsMu.Unlock()
	c.maybePromote()
	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	require.False(t, c.Standby(active), "past the hold, the better tunnel comes back")
}

// An active tunnel carrying a stream is never swapped, so the swap waits for streams to
// drain.
func TestPromoter_NeverSwapsWhileTheActiveTunnelCarriesAStream(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 200, 40)
	defer cleanup()

	st, err := active.Open()
	require.NoError(t, err)
	require.Eventually(t, func() bool { return active.NumStreams() == 1 }, time.Second, 5*time.Millisecond)

	for range 10 {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
	}
	require.True(t, c.Standby(standby), "the swap is deferred until the transfer drains")

	// Drained: the same advantage now swaps.
	require.NoError(t, st.Close())
	require.Eventually(t, func() bool { return active.NumStreams() == 0 }, time.Second, 5*time.Millisecond)
	c.maybePromote()
	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	require.False(t, c.Standby(standby), "with the tunnel idle the swap goes through")
}

// A standby that stopped answering is not swapped in voluntarily. A failover still takes
// it (promoteBestStandby).
func TestPromoter_StaleStandbyIsNotAVoluntaryCandidate(t *testing.T) {
	c, _, standby, cleanup := promoterClient(t, 200, 20)
	defer cleanup()
	c.sessionsMu.Lock()
	c.recvStamp[standby].stamp.Store(time.Now().Add(-10 * standbyRTTStale).UnixNano())
	c.sessionsMu.Unlock()

	for range 5 {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
	}
	require.True(t, c.Standby(standby))
}

// Both switches are reported, with the numbers that decided them, so churn is
// countable in both directions from `visor state`.
func TestPromoter_SwapReportsAParkAndAPromote(t *testing.T) {
	c, _, _, cleanup := promoterClient(t, 200, 40)
	defer cleanup()
	rec := newNoteRecorder(2)
	c.muxNote = rec.note
	c.startMuxNotes()
	defer close(c.closeC)

	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()

	select {
	case <-rec.done:
	case <-time.After(2 * time.Second):
		t.Fatalf("the swap was not reported: %+v", rec.events())
	}
	got := rec.events()
	require.Equal(t, router.MuxEventTunnelParked, got[0].event, "the park comes first: the active set is never momentarily two wide")
	require.EqualValues(t, 1000, got[0].port)
	require.Equal(t, TunnelRoleStandby, got[0].role)
	require.Contains(t, got[0].reason, "promoter: standby beat an unproductive active by 5.00x")
	require.Contains(t, got[0].reason, "goodput unmeasured vs unmeasured",
		"an RTT swap says so, and says that neither side had bytes behind it")

	require.Equal(t, router.MuxEventTunnelPromoted, got[1].event)
	require.EqualValues(t, 1001, got[1].port)
	require.Equal(t, TunnelRoleActive, got[1].role)
}

// While all is idle, an unmeasured standby is offered the next sibling chunk stream, its
// only way to get a capacity (#4965).
func TestPromoter_AuditionOffersASiblingChunkStreamToAnUnprovenStandby(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 100, 95) // inside the margin: a plausible candidate, not a swap
	defer cleanup()

	c.maybePromote()
	require.Equal(t, []*yamux.Session{standby}, c.auditionsArmed(), "the unproven standby is on offer")

	require.Same(t, standby, c.pickSessionKind(pickRecv, pickSibling), "and the next sibling chunk auditions it")
	require.Same(t, active, c.pickSessionKind(pickRecv, pickSibling), "one stream per offer; the next goes back to the active tunnel")
	require.True(t, c.Standby(standby), "an audition is a measurement, not a promotion")
}

// The audition must never take the entry stream, which carries chunk0 for a split GET, or
// a cold standby holds up the whole download.
func TestPromoter_AuditionNeverTakesTheEntryStream(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 100, 95)
	defer cleanup()

	c.maybePromote()
	require.Equal(t, []*yamux.Session{standby}, c.auditionsArmed())

	require.Same(t, active, c.pickSession(), "the entry stream — stream0, chunk0 of a splittable GET — stays on an active tunnel")
	require.Equal(t, []*yamux.Session{standby}, c.auditionsArmed(), "and the offer is not spent on it either: it waits")

	// stream0 is now in flight, which is the normal condition of every sibling
	// pick that follows it. The offer is still there for the first of them.
	st, err := active.Open()
	require.NoError(t, err)
	defer st.Close() //nolint:errcheck
	require.Eventually(t, func() bool { return active.NumStreams() == 1 }, time.Second, 5*time.Millisecond)

	require.Same(t, standby, c.pickSessionKind(pickRecv, pickSibling), "the first sibling chunk takes the audition")
	require.Same(t, active, c.pickSessionKind(pickRecv, pickSibling), "one stream per offer")
	require.True(t, c.Standby(standby), "an audition is a measurement, not a promotion")
}

// ...and it never touches a transfer: with any tunnel busy no offer is made.
func TestPromoter_NoAuditionIsOfferedWhileAnythingIsBusy(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 100, 95)
	defer cleanup()

	st, err := active.Open()
	require.NoError(t, err)
	defer st.Close() //nolint:errcheck
	require.Eventually(t, func() bool { return active.NumStreams() == 1 }, time.Second, 5*time.Millisecond)

	// No offer is made while the transfer runs, so nothing can consume one.
	for range 3 {
		c.maybePromote()
		require.Empty(t, c.auditionsArmed(), "an audition is armed only from a quiet moment")
	}
	require.Same(t, active, c.pickSessionKind(pickRecv, pickSibling), "a busy client places streams as usual")
	require.True(t, c.Standby(standby))
}

// A standby with goodput measured within tunnel.goodput_fresh needs no audition.
func TestPromoter_NoAuditionForAProvenStandby(t *testing.T) {
	c, _, standby, cleanup := promoterClient(t, 100, 95)
	defer cleanup()
	setGoodput(c, standby, 8e6)

	c.maybePromote()
	require.Empty(t, c.auditionsArmed())
}

// A client with no pool is inert: the promoter must cost a proxy running
// --standby-pool 0 nothing but the call.
func TestPromoter_NoPoolIsANoOp(t *testing.T) {
	c, _, cleanup := failoverClient(t)
	defer cleanup()
	for range 5 {
		c.maybePromote()
	}
	require.Equal(t, 1, c.activeLiveCount())
	c.sessionsMu.Lock()
	require.Empty(t, c.promoteSince)
	c.sessionsMu.Unlock()
	require.Empty(t, c.auditionsArmed())
}

// The first tick that sees a session closed fails over, and the standby is active before
// the promoter decides anything, with the failover's reason.
func TestPromoter_ATickThatSeesTheCloseRetiresBeforeItDecides(t *testing.T) {
	// The standby is WORSE than the active tunnel, so the promoter would never
	// choose it — only the failover can explain it carrying streams.
	c, active, standby, cleanup := promoterClient(t, 40, 200)
	defer cleanup()
	rec := newNoteRecorder(2)
	c.muxNote = rec.note
	c.startMuxNotes()
	defer close(c.closeC)

	require.NoError(t, active.Close())
	require.Eventually(t, active.IsClosed, time.Second, 5*time.Millisecond)

	c.maybePromote() // the promoter tick is the first to see it
	require.False(t, c.Standby(standby), "promoted on the very tick that saw the close")
	require.Equal(t, 1, c.activeLiveCount())
	require.Same(t, standby, c.pickSessionFor(pickAny))

	select {
	case <-rec.done:
	case <-time.After(2 * time.Second):
		t.Fatalf("the failover was not reported: %+v", rec.events())
	}
	got := rec.events()
	require.Equal(t, router.MuxEventTunnelRetired, got[0].event)
	require.Equal(t, "tunnel session closed", got[0].reason)
	require.Equal(t, router.MuxEventTunnelPromoted, got[1].event)
	require.Equal(t, "failover: active tunnel died", got[1].reason,
		"the retire owns this promote; a promoter decision would have had to wait for the hold")

	// Later ticks must not spend another standby on the same corpse.
	for range 5 {
		c.maybePromote()
	}
	require.Len(t, rec.events(), 2, "the retire is once-only")
}

// The sweep is what every loop branch calls, and it answers each death once.
func TestSweepClosedTunnels_RetiresEachTunnelOnce(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 40, 200)
	defer cleanup()

	require.Zero(t, c.sweepClosedTunnels(), "nothing closed, nothing to do")
	require.NoError(t, active.Close())
	require.Eventually(t, active.IsClosed, time.Second, 5*time.Millisecond)

	require.Equal(t, 1, c.sweepClosedTunnels())
	require.Zero(t, c.sweepClosedTunnels(), "the second sweep finds the ledger already closed")
	require.False(t, c.Standby(standby))
}

// The windowed minimum is the statistic, so a ping spike under load does not hide what the
// path really costs.
func TestTunnelRTTWindow_MinimumSurvivesASpike(t *testing.T) {
	now := time.Now()
	var w tunnelRTTWindow
	for _, ms := range []float64{37, 136, 771, 955, 435} {
		w.push(ms, now)
	}
	require.EqualValues(t, 37, w.minMs(now))

	// Past the window the old minimum is gone and the recent truth stands.
	later := now.Add(2 * tunnelRTTMinWindow)
	w.push(400, later)
	require.EqualValues(t, 400, w.minMs(later))

	// Non-positive samples are not samples.
	w.push(0, later)
	w.push(-1, later)
	require.EqualValues(t, 400, w.minMs(later))
}

// A standby still carrying its audition stream is busy, so the offer must not re-arm under
// it.
func TestPromoter_NoAuditionWhileTheAuditionedStandbyIsStillBusy(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 100, 95)
	defer cleanup()

	c.maybePromote()
	require.Equal(t, []*yamux.Session{standby}, c.auditionsArmed())
	require.Same(t, standby, c.pickSessionKind(pickRecv, pickSibling), "a sibling chunk stream takes the offer")

	st, err := standby.Open()
	require.NoError(t, err)
	require.Eventually(t, func() bool { return standby.NumStreams() == 1 }, time.Second, 5*time.Millisecond)

	// The transfer outlives the per-tunnel rate limit, so that guard is no
	// longer what keeps the offer from coming back.
	c.sessionsMu.Lock()
	c.auditionedAt[standby] = time.Now().Add(-2 * tunnelAuditionEvery)
	c.sessionsMu.Unlock()

	for range 3 {
		c.maybePromote()
		require.Empty(t, c.auditionsArmed(), "a busy standby is in flight, not idle")
	}
	require.Same(t, active, c.pickSessionKind(pickRecv, pickSibling), "so the next chunk stream goes to the measured tunnel")
	require.NoError(t, st.Close())
}

// --- the capacity-aware rule -----------------------------------------------

// setGoodput gives one tunnel a MEASURED delivered goodput, the way an
// audition (or a spell in the active set) would have.
func setGoodput(c *Client, s *yamux.Session, bps float64) {
	c.sessionsMu.Lock()
	m := c.recvStamp[s]
	c.sessionsMu.Unlock()
	m.mu.Lock()
	m.gpBps, m.gpWins, m.gpAt = bps, tunnelGoodputMinWindows, time.Now()
	m.mu.Unlock()
}

// moveBytes puts n bytes on a tunnel's wire counters, so the next promoter
// tick sees them as traffic that happened since the previous one.
func moveBytes(c *Client, s *yamux.Session, n uint64) {
	c.sessionsMu.Lock()
	m := c.recvStamp[s]
	c.sessionsMu.Unlock()
	m.rx.Add(n)
}

// A near standby with a better RTT but a third of the active tunnel's throughput must
// never be swapped in.
func TestPromoter_RTTBetterButSlowerStandbyIsNotPromoted(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 384, 132) // 2.91x on RTT
	defer cleanup()
	setGoodput(c, active, 9<<20)  // 9 MB/s — the tunnel carrying the bytes
	setGoodput(c, standby, 3<<20) // 3 MB/s — near, and a third as fat

	for range 10 {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
	}
	require.True(t, c.Standby(standby), "a measured comparison decides, and RTT gets no second vote")
	require.False(t, c.Standby(active))
}

// A standby measured delivering more is swapped in after the hold, like any other swap.
func TestPromoter_GoodputBetterStandbyIsPromotedAfterTheHold(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 40, 384) // RTT says KEEP the active one
	defer cleanup()
	setGoodput(c, active, 2<<20)
	setGoodput(c, standby, 9<<20) // 4.5x, clear of the 1.5x margin

	c.maybePromote()
	require.True(t, c.Standby(standby), "the first qualifying tick only starts the clock")

	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	require.False(t, c.Standby(standby), "held for the whole window; swap")
	require.True(t, c.Standby(active))
	require.Equal(t, 1, c.activeLiveCount(), "a swap, not a widening")
}

// An advantage inside the goodput margin is noise, however long it lasts.
func TestPromoter_GoodputInsideTheMarginNeverSwaps(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 200, 40)
	defer cleanup()
	setGoodput(c, active, 6<<20)
	setGoodput(c, standby, 8<<20) // 1.33x — inside 1.5x

	for range 10 {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
	}
	require.True(t, c.Standby(standby),
		"1.33x is inside the goodput margin, and the 5x RTT advantage does not rescue it")
	require.False(t, c.Standby(active))
}

// A striped upload has gaps between chunk streams, so bytes on the wire, not stream
// counts, must block the swap.
func TestPromoter_NoSwapWhileBytesAreMovingOnTheActiveTunnel(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 200, 40)
	defer cleanup()

	// A first tick establishes the byte baseline. The active tunnel is idle
	// and unmeasured here, so the RTT rule is live and would otherwise swap.
	c.maybePromote()
	require.True(t, c.Standby(standby))

	// Now the upload is in flight: no stream is open at this instant, but the
	// tunnel has moved a chunk's worth of bytes since the last tick.
	for range 10 {
		moveBytes(c, active, uint64(tunnelPromoteQuietBytes)*4) //nolint:gosec // a positive test constant
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
		require.Zero(t, active.NumStreams(), "the gap between two chunks: no stream is open")
	}
	require.True(t, c.Standby(standby), "a tunnel moving bytes is mid-transfer, and mid-transfer is never parked")

	// The upload finishes. One quiet tick and the same advantage goes through.
	c.maybePromote()
	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	require.False(t, c.Standby(standby), "between transfers the swap is free, and it happens")
}

// Outstanding chunk or upload work counts as mid-transfer even before its first byte.
func TestPromoter_NoSwapWhileTheActiveTunnelHoldsOutstandingWork(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 200, 40)
	defer cleanup()
	c.sessionsMu.Lock()
	m := c.recvStamp[active]
	c.sessionsMu.Unlock()
	m.startWork(time.Now())

	for range 10 {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
	}
	require.True(t, c.Standby(standby), "a chunk is outstanding on it; the swap waits")

	m.endWork()
	c.maybePromote()
	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	require.False(t, c.Standby(standby))
}

// pool.freeze stops every discretionary swap, the capacity-driven one
// included: the operator is holding the active set still.
func TestPromoter_FreezeBlocksAGoodputSwap(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	c, active, standby, cleanup := promoterClient(t, 200, 40)
	defer cleanup()
	setGoodput(c, active, 1<<20)
	setGoodput(c, standby, 9<<20) // 9x: as clear as an advantage gets

	require.True(t, skysettings.Apply(map[string]int64{skysettings.PoolFreeze: 1}))
	for range 10 {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
	}
	require.True(t, c.Standby(standby), "frozen: no discretionary swap, whatever was measured")

	require.True(t, skysettings.Reset())
	c.maybePromote()
	backdatePromoteClock(c, tunnelPromoteHold)
	c.maybePromote()
	require.False(t, c.Standby(standby), "un-frozen, the same advantage swaps")
}

// ...but a DEAD active tunnel is replaced in the same tick regardless: the
// failover path is untouched by any of this, freeze and measurements alike.
func TestPromoter_DeadActiveIsReplacedEvenFrozen(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	c, active, standby, cleanup := promoterClient(t, 40, 200) // the standby is WORSE; only a failover explains a promote
	defer cleanup()
	setGoodput(c, active, 9<<20)
	require.True(t, skysettings.Apply(map[string]int64{skysettings.PoolFreeze: 1}))

	require.NoError(t, active.Close())
	require.Eventually(t, active.IsClosed, time.Second, 5*time.Millisecond)

	c.maybePromote()
	require.False(t, c.Standby(standby), "a dead active is replaced on the very tick that sees it, frozen or not")
	require.Equal(t, 1, c.activeLiveCount())
}

// The rule itself, as a table. Everything above drives it through a live
// client; this pins the decision on its own.
func TestChooseSwap(t *testing.T) {
	gp := func(bps float64, rtt float64) tunnelCandidate {
		return tunnelCandidate{gp: bps, gpOK: true, rtt: rtt}
	}
	unmeasured := func(rtt float64) tunnelCandidate { return tunnelCandidate{rtt: rtt} }

	t.Run("goodput decides and RTT does not overrule it", func(t *testing.T) {
		worst, best, byGoodput := chooseSwap(
			[]tunnelCandidate{gp(9<<20, 384)}, []tunnelCandidate{gp(3<<20, 132)})
		require.Nil(t, worst)
		require.Nil(t, best)
		require.False(t, byGoodput)
	})
	t.Run("a measured advantage past the margin swaps", func(t *testing.T) {
		worst, best, byGoodput := chooseSwap(
			[]tunnelCandidate{gp(2<<20, 40)}, []tunnelCandidate{gp(9<<20, 384)})
		require.NotNil(t, worst)
		require.NotNil(t, best)
		require.True(t, byGoodput)
	})
	t.Run("an active measured delivering nothing is replaced by any measured standby", func(t *testing.T) {
		_, best, byGoodput := chooseSwap(
			[]tunnelCandidate{gp(0, 40)}, []tunnelCandidate{gp(1<<20, 900)})
		require.NotNil(t, best)
		require.True(t, byGoodput)
	})
	t.Run("RTT decides only when the active was never measured productive", func(t *testing.T) {
		worst, best, byGoodput := chooseSwap(
			[]tunnelCandidate{unmeasured(200)}, []tunnelCandidate{unmeasured(40)})
		require.NotNil(t, worst)
		require.NotNil(t, best)
		require.False(t, byGoodput)
	})
	t.Run("a productive active is never parked on RTT alone", func(t *testing.T) {
		worst, _, _ := chooseSwap(
			[]tunnelCandidate{gp(9<<20, 384)}, []tunnelCandidate{unmeasured(40)})
		require.Nil(t, worst, "the standby has no measurement to beat 9 MB/s with")
	})
	t.Run("a trickling active is below the productive floor, so RTT may still park it", func(t *testing.T) {
		worst, _, byGoodput := chooseSwap(
			[]tunnelCandidate{gp(float64(tunnelPromoteIdleBps)/2, 200)}, []tunnelCandidate{unmeasured(40)})
		require.NotNil(t, worst)
		require.False(t, byGoodput)
	})
	t.Run("a carrying active is not a candidate at all", func(t *testing.T) {
		a := gp(0, 900)
		a.carrying = true
		worst, _, _ := chooseSwap([]tunnelCandidate{a}, []tunnelCandidate{gp(9<<20, 40)})
		require.Nil(t, worst)
	})
	t.Run("the weakest active is the one given up", func(t *testing.T) {
		worst, _, byGoodput := chooseSwap(
			[]tunnelCandidate{gp(9<<20, 100), gp(1<<20, 50)}, []tunnelCandidate{gp(8<<20, 300)})
		require.NotNil(t, worst)
		require.EqualValues(t, 1<<20, worst.gp, "the 1 MB/s tunnel goes, not the 9 MB/s one beside it")
		require.True(t, byGoodput)
	})
}

// Near-equal tunnels must not trade places forever. Margin, hold and park hold are driven
// over many ticks.
func TestPromoter_MeasuredTunnelsDoNotPingPong(t *testing.T) {
	c, active, standby, cleanup := promoterClient(t, 100, 100)
	defer cleanup()

	// swaps counts every change of role across the whole run.
	was := c.Standby(standby)
	swaps := 0
	tick := func() {
		c.maybePromote()
		backdatePromoteClock(c, 2*tunnelPromoteHold)
		if now := c.Standby(standby); now != was {
			swaps++
			was = now
		}
	}

	// The standby is better, but only by 1.4x — inside the 1.5x margin.
	setGoodput(c, active, 5<<20)
	setGoodput(c, standby, 7<<20)
	for range 40 {
		tick()
	}
	require.True(t, c.Standby(standby))
	require.Zero(t, swaps, "inside the margin nothing moves at all")

	// Make it clearly better, then reverse on winning. One swap follows and the park hold
	// refuses the trade back.
	setGoodput(c, standby, 9<<20)
	for range 40 {
		tick()
		if !c.Standby(standby) {
			setGoodput(c, active, 9<<20) // the parked tunnel now looks best
			setGoodput(c, standby, 1<<20)
		}
	}
	require.Equal(t, 1, swaps, "exactly one swap, and no trade back inside the park hold")
}

// --- the parallel audition ---------------------------------------------------

// auditionClient builds one active tunnel and n unproven standbys with distinct RTTs and
// measured ages. A zero measuredAgo means never measured.
func auditionClient(t *testing.T, rtts []float64, measuredAgo []time.Duration) (*Client, []*yamux.Session) {
	t.Helper()
	c := &Client{closeC: make(chan struct{}), streams: map[streamKey]streamMeta{}}
	c.recvStamp = map[*yamux.Session]*tunnelMeter{}
	c.standby = map[*yamux.Session]bool{}
	now := time.Now()

	mk := func(rtt float64, port routing.Port, standby bool, ago time.Duration) *yamux.Session {
		s := newClosingPeerSession(t)
		m := new(tunnelMeter)
		m.port = port
		m.rttMs = rtt
		m.rttWin.push(rtt, now)
		m.stamp.Store(now.UnixNano())
		if ago > 0 {
			// Measured, but long enough ago that goodput() no longer counts it
			// — an unproven standby with a stale number behind it.
			m.gpBps, m.gpWins, m.gpAt = 1e6, tunnelGoodputMinWindows, now.Add(-ago)
		}
		c.sessions = append(c.sessions, s)
		c.recvStamp[s] = m
		if standby {
			c.standby[s] = true
		}
		return s
	}
	mk(100, 1000, false, 0)
	out := make([]*yamux.Session, 0, len(rtts))
	for i, rtt := range rtts {
		out = append(out, mk(rtt, routing.Port(1001+i), true, measuredAgo[i])) //nolint:gosec
	}
	c.SetTunnelTarget(1)
	return c, out
}

// Up to tunnel.audition_parallel offers stand at once, since one at a time measures a pool
// too slowly to keep up.
func TestPromoter_AuditionsUpToTheParallelBound(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	c, standbys := auditionClient(t,
		[]float64{90, 95, 92, 99, 91},
		[]time.Duration{0, 0, 0, 0, 0})

	c.maybePromote()
	require.Len(t, c.auditionsArmed(), tunnelAuditionParallel, "three offers, not one and not five")

	// ...and the bound is a live knob, not a constant.
	require.True(t, skysettings.Apply(map[string]int64{skysettings.TunnelAuditionParallel: 5}))
	c.maybePromote()
	require.Len(t, c.auditionsArmed(), 5)
	require.Len(t, standbys, 5)

	// One stream per offer, and each offer goes to a different tunnel.
	seen := map[*yamux.Session]bool{}
	for range 5 {
		s := c.pickSessionKind(pickRecv, pickSibling)
		require.True(t, c.Standby(s), "each sibling chunk takes one standby's offer")
		require.False(t, seen[s], "an offer is consumed, so no tunnel auditions twice")
		seen[s] = true
	}
	require.Empty(t, c.auditionsArmed(), "every offer spent")
	require.False(t, c.Standby(c.pickSessionKind(pickRecv, pickSibling)), "and the next chunk goes back to the active tunnel")
}

// The offers go to the standbys measured LONGEST ago — never measured first —
// so a pool rotates rather than re-auditioning whatever pings best.
func TestPromoter_AuditionsTheOldestMeasuredStandbysFirst(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	// The never-measured tunnel pings worst, so RTT order would fail. All ages are past the
	// freshness window, since a boundary age fails on Windows' coarse clock.
	fresh := setTunnelGoodputFresh()
	c, sb := auditionClient(t,
		[]float64{99, 40, 45, 90},
		[]time.Duration{0, fresh + time.Minute, fresh + 2*time.Minute, fresh + 10*time.Minute})
	never, recent, older, oldest := sb[0], sb[1], sb[2], sb[3]

	c.maybePromote()
	armed := c.auditionsArmed()
	require.Len(t, armed, tunnelAuditionParallel)
	require.Contains(t, armed, never, "a tunnel that has never been measured is the oldest there is")
	require.Contains(t, armed, oldest)
	require.Contains(t, armed, older)
	require.NotContains(t, armed, recent, "the most recently measured standby waits its turn")
}

// Every existing rail still holds with several offers standing: nothing is
// armed while ANY tunnel is busy, and a proven standby is never a candidate.
func TestPromoter_ParallelAuditionsAreStillIdleOnlyAndUnprovenOnly(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	c, sb := auditionClient(t,
		[]float64{90, 95, 92},
		[]time.Duration{0, 0, 0})

	// One standby has a FRESH measurement: an audition would teach nothing.
	setGoodput(c, sb[0], 8e6)
	c.maybePromote()
	armed := c.auditionsArmed()
	require.Len(t, armed, 2)
	require.NotContains(t, armed, sb[0], "a proven standby is not a candidate")

	// Something goes busy: no further offer is armed, however much room the
	// parallel bound leaves.
	c.sessionsMu.Lock()
	c.auditions = map[*yamux.Session]time.Time{}
	c.auditionedAt = map[*yamux.Session]time.Time{}
	c.sessionsMu.Unlock()
	st, err := sb[1].Open()
	require.NoError(t, err)
	defer st.Close() //nolint:errcheck
	require.Eventually(t, func() bool { return sb[1].NumStreams() == 1 }, time.Second, 5*time.Millisecond)

	for range 3 {
		c.maybePromote()
		require.Empty(t, c.auditionsArmed(), "an audition is armed only from a quiet moment")
	}
}
