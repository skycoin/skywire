// Package router pkg/router/recovery_diag_test.go c2-net-routing
//
// Tests the loss-recovery diagnostics (the recovery object of mux_route_groups), which tell
// missing SACKs from SACKs for sequences no longer held.
package router

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/routing"
)

// TestRetxBufferStats checks occupancy and the lowest and highest held sequence. A stuck
// frontier below RetxMinSeq can never be refilled.
func TestRetxBufferStats(t *testing.T) {
	rb := newRetxBuffer(16)

	held, minSeq, maxSeq := rb.Stats()
	require.Equal(t, 0, held)
	require.EqualValues(t, 0, minSeq)
	require.EqualValues(t, 0, maxSeq)

	tpID := uuid.New()
	for _, seq := range []uint32{7, 3, 12} {
		rb.Store(seq, []byte("payload"), tpID)
	}

	held, minSeq, maxSeq = rb.Stats()
	require.Equal(t, 3, held)
	require.EqualValues(t, 3, minSeq)
	require.EqualValues(t, 12, maxSeq)

	// A SACK acking everything through 7 purges 3 and 7, leaving only 12 — the
	// range must follow, not just the count.
	rb.ProcessSACK(7, nil, 0)
	held, minSeq, maxSeq = rb.Stats()
	require.Equal(t, 1, held)
	require.EqualValues(t, 12, minSeq)
	require.EqualValues(t, 12, maxSeq)
}

// TestRecoveryCountersSkippedMissingAndSACKsRecv checks both wedge counters reach the
// MuxStats recovery snapshot.
func TestRecoveryCountersSkippedMissingAndSACKsRecv(t *testing.T) {
	rg, _, _ := createMuxRouteGroup(t, 1)
	rg.mux.sackEnabled = true

	// With an empty retx buffer, resendSeqs must skip and count each sequence, not error.
	require.NoError(t, rg.resendSeqs([]uint32{41, 42, 43}))
	require.EqualValues(t, 3, rg.mux.retxSkippedMissing.Load())

	// A sequence we DO hold is not counted as skipped.
	rg.mux.retxBuf.Store(44, []byte("held"), uuid.Nil)
	require.EqualValues(t, 3, rg.mux.retxSkippedMissing.Load())

	// A SACK is counted before the retransmit decision, even if it asks for nothing.
	require.EqualValues(t, 0, rg.mux.sacksRecv.Load())
	require.NoError(t, rg.handleSACKPacket(routing.MakeSACKPacket(routing.RouteID(1), 40, nil)))
	require.NoError(t, rg.handleSACKPacket(routing.MakeSACKPacket(routing.RouteID(1), 41, nil)))
	require.EqualValues(t, 2, rg.mux.sacksRecv.Load())

	rec := rg.MuxStats().Recovery
	require.NotNil(t, rec)
	require.EqualValues(t, 3, rec.RetxSkippedMissing)
	require.EqualValues(t, 2, rec.SACKsRecv)
	require.EqualValues(t, 41, rec.LastSACKRecvContig)
	require.GreaterOrEqual(t, rec.LastSACKRecvMsAgo, float64(0))
	require.EqualValues(t, 1, rec.RetxHeld)
	require.EqualValues(t, 44, rec.RetxMinSeq)
	require.EqualValues(t, 44, rec.RetxMaxSeq)
	// No SACK has been SENT from this group, so the outbound age must read
	// "never" (-1) rather than "just now" (0).
	require.EqualValues(t, 0, rec.SACKsSent)
	require.EqualValues(t, -1, rec.LastSACKSentMsAgo)
}
