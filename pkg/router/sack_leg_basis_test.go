// Package router pkg/router/sack_leg_basis_test.go c2-net-routing
package router

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// storeAged puts a frame in the retx buffer with its leg and age, as the send path would.
func storeAged(m *routeMux, seq uint32, tp uuid.UUID, age time.Duration) {
	m.retxBuf.Store(seq, []byte("frame"), tp)
	m.retxBuf.mu.Lock()
	m.retxBuf.entries[seq].sentAt = time.Now().Add(-age)
	m.retxBuf.mu.Unlock()
}

// TestSACKDefersFrameYoungerThanItsLegBasis checks a slow leg's young frame is deferred
// while the fast leg's is resent.
func TestSACKDefersFrameYoungerThanItsLegBasis(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("sack-leg-basis-test")
	m := newRouteMux(log, true)
	// Near first hops make the group basis read fast for both, so its threshold is the 60 ms
	// floor.
	setLegRTTs(m, []float64{30, 30})
	fast, slow := uuid.New(), uuid.New()
	m.setLegE2ERTT(fast, 30)
	m.setLegE2ERTT(slow, 150)
	require.Equal(t, rackFloorDefault, m.rackThreshold(), "group threshold at its floor")

	// Seq 7 rode the slow leg, seq 8 the fast one; both 100 ms old — past the
	// group's 60 ms, well inside the slow leg's 150×1.25 = 187.5 ms.
	storeAged(m, 7, slow, 100*time.Millisecond)
	storeAged(m, 8, fast, 100*time.Millisecond)

	got := m.onSACKReceived(6, []uint64{0b100}, 0, false) // bit 2 = seq 9 received
	require.Equal(t, []uint32{8}, got, "only the fast leg's hole is overdue")
	require.Equal(t, uint64(1), m.retxDeferredYoung.Load(),
		"the slow leg's in-flight frame is counted as deferred, not retransmitted")
}

// TestSACKRetransmitsOncePastLegBasis checks deferral only delays recovery, and the frame
// is resent once it ages.
func TestSACKRetransmitsOncePastLegBasis(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("sack-leg-basis-test")
	m := newRouteMux(log, true)
	setLegRTTs(m, []float64{30, 30})
	slow := uuid.New()
	m.setLegE2ERTT(slow, 150)

	storeAged(m, 7, slow, 400*time.Millisecond) // > 150 ms × 1.25
	got := m.onSACKReceived(6, []uint64{0b100}, 0, false)
	require.Equal(t, []uint32{7}, got, "past its own leg's basis the hole is a loss")
	require.Zero(t, m.retxDeferredYoung.Load())
}

// TestQueueDeepLegWaitsBasisPlusMargin checks a leg past rackCeilDefault waits basis plus
// margin, not the mean.
func TestQueueDeepLegWaitsBasisPlusMargin(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("sack-leg-basis-test")
	m := newRouteMux(log, true)
	setLegRTTs(m, []float64{20})
	deep := uuid.New()
	for range 6 {
		m.recordAckDelayTp(deep, 2*time.Second) // a queue-deep leg: basis ≈ 2 s
	}
	require.Greater(t, m.rackThresholdFor(deep), 2*time.Second,
		"a basis past rackCeilDefault still earns its reorder margin")

	storeAged(m, 7, deep, 2200*time.Millisecond) // above the bare basis, below basis×1.25
	require.Empty(t, m.onSACKReceived(6, []uint64{0b100}, 0, false),
		"a frame inside the leg's basis+margin is in flight, not lost")
	require.Equal(t, uint64(1), m.retxDeferredYoung.Load())
}

// TestSingleLegGroupJudgedByGroupThreshold checks that with one leg nothing is deferred.
func TestSingleLegGroupJudgedByGroupThreshold(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("sack-leg-basis-test")
	m := newRouteMux(log, true)
	setLegRTTs(m, []float64{200}) // group threshold = 200 × 1.25 = 250 ms
	only := uuid.New()
	m.setLegE2ERTT(only, 200)
	require.Equal(t, m.rackThreshold(), m.rackThresholdFor(only),
		"a leg at the group basis keeps the group threshold")

	storeAged(m, 7, only, 100*time.Millisecond)
	require.Empty(t, m.onSACKReceived(6, []uint64{0b100}, 0, false), "younger than the threshold")
	require.Zero(t, m.retxDeferredYoung.Load(), "no per-leg deferral on a single-leg group")

	storeAged(m, 7, only, 400*time.Millisecond)
	require.Equal(t, []uint32{7}, m.onSACKReceived(6, []uint64{0b100}, 0, false), "older than the threshold")
	require.Zero(t, m.retxDeferredYoung.Load())
}
