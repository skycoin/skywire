package router

import (
	"fmt"
	"io"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// TestFirstFrameLost loses sequence 0 and its first repair, and expects the
// stream to arrive whole.
func TestFirstFrameLost(t *testing.T) {
	log := logging.MustGetLogger("first-frame")
	sender, receiver := newRouteMux(log, true), newRouteMux(log, true)
	setLegRTTs(sender, []float64{50})
	const frames = 5
	for seq := range uint32(frames) {
		sender.retxBuf.Store(seq, fmt.Appendf(nil, "frame %d", seq), uuid.Nil)
	}
	now := time.Now()
	sender.lastSendNano.Store(now.UnixNano())

	for seq := uint32(1); seq < frames; seq++ {
		delivered, _ := receiver.deliverData(nil, seq, sender.retxBuf.Get(seq))
		require.Empty(t, delivered)
	}
	require.False(t, receiver.sackTracker.Ready(), "a SACK now would acknowledge sequence 0")

	// The probe names sequence 0 for as long as it is not acknowledged.
	for probe := range routersettings.TLPMaxProbes.Int() + 3 {
		wait := sender.ptoInterval() << min(probe, tlpStartBackoffShiftMax)
		_, due := sender.tlpProbeSeq(now.Add(wait - time.Millisecond))
		require.False(t, due, "probe %d came early", probe)
		seq, due := sender.tlpProbeSeq(now.Add(wait + time.Millisecond))
		require.True(t, due, "probe %d", probe)
		require.Zero(t, seq)
	}

	delivered, _ := receiver.deliverData(nil, 0, sender.retxBuf.Get(0))
	require.Len(t, delivered, frames)
	for seq, payload := range delivered {
		require.Equal(t, fmt.Sprintf("frame %d", seq), string(payload))
	}
	require.True(t, receiver.sackTracker.Ready())
	last, words := receiver.generateSACK()
	require.Equal(t, uint32(frames-1), last)
	require.Empty(t, sender.onSACKReceived(last, words, 0, false))
	_, held := sender.retxBuf.MaxSeq()
	require.False(t, held)
	require.Zero(t, sender.tlpProbeCount.Load())
}

// TestFirstSACKRestoresProbeBudget acknowledges only sequence 0, which does not
// move the contiguous number.
func TestFirstSACKRestoresProbeBudget(t *testing.T) {
	m := newRouteMux(logging.MustGetLogger("first-sack"), true)
	m.retxBuf.Store(0, []byte("a"), uuid.Nil)
	m.retxBuf.Store(1, []byte("b"), uuid.Nil)
	m.tlpProbeCount.Store(9)
	m.lastSendNano.Store(time.Now().UnixNano())
	m.onSACKReceived(0, nil, 0, false)
	seq, due := m.tlpProbeSeq(time.Now().Add(time.Minute))
	require.True(t, due)
	require.Equal(t, uint32(1), seq)
}

// TestPausedReaderLosesNothing fills the reader's queue and lets it wait.
func TestPausedReaderLosesNothing(t *testing.T) {
	rg := createRouteGroup(DefaultRouteGroupConfig())
	frames := cap(rg.readCh) + 3
	done := make(chan error, 1)
	go func() {
		for i := range frames {
			if err := rg.deliver([]byte{byte(i)}); err != nil {
				done <- err
				return
			}
		}
		done <- rg.deliver([]byte("never read"))
	}()
	require.Eventually(t, func() bool { return len(rg.readCh) == cap(rg.readCh) }, 5*time.Second, time.Millisecond)
	for i := range frames {
		require.Equal(t, []byte{byte(i)}, <-rg.readCh)
	}
	for range cap(rg.readCh) - 1 { // leave no room
		select {
		case rg.readCh <- nil:
		default:
		}
	}
	close(rg.closed)
	select {
	case err := <-done:
		if err != nil {
			require.ErrorIs(t, err, io.ErrClosedPipe)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("deliver did not end when the group closed")
	}
}

// TestReplayWindowMatchesSet compares the window with a plain set of counters.
func TestReplayWindowMatchesSet(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 1)) //nolint:gosec
	for range 20 {
		var dc DatagramCipher
		seen := make(map[uint64]bool)
		var top uint64
		for range 20000 {
			var counter uint64
			switch random.IntN(10) {
			case 0:
				counter = top + random.Uint64N(3*replayWindowSize)
			case 1, 2, 3:
				counter = top + 1 + random.Uint64N(3)
			default:
				counter = top - min(top, random.Uint64N(replayWindowSize+100))
			}
			fresh := !seen[counter] && counter+replayWindowSize > top
			require.Equal(t, fresh, dc.replayPrecheck(counter), "counter %d top %d", counter, top)
			if fresh {
				require.True(t, dc.replayCommit(counter))
				require.False(t, dc.replayPrecheck(counter), "counter %d replayed", counter)
				seen[counter] = true
				top = max(top, counter)
			}
		}
	}
}
