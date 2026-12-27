// Package cxosub pkg/cxo/cxosub/cycle_done_test.go c2-net-cxo
package cxosub

import (
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

// TestCycleLoopStopDoesNotPanicOnNilDone checks that the cycle goroutine closes the done
// channel it owns. A regression panics and kills the test binary.
func TestCycleLoopStopDoesNotPanicOnNilDone(t *testing.T) {
	m := NewManager(Deps{Log: logging.MustGetLogger("cxosub-test")}, time.Millisecond)
	m.grace = 10 * time.Millisecond

	const fk = FeedTPDUptime

	m.mu.Lock()
	m.acquireFeedLocked(fk)
	m.mu.Unlock()

	// Drop the last reference so the grace timer is armed. When it fires it
	// nils f.done and cancels the cycle's context.
	m.mu.Lock()
	m.releaseFeedLocked(fk)
	m.mu.Unlock()

	// Outlast the grace timer and the cycle goroutine's unwind.
	time.Sleep(500 * time.Millisecond)

	m.mu.Lock()
	f, ok := m.feeds[fk]
	stopped := !ok || f.cancel == nil
	m.mu.Unlock()
	if !stopped {
		t.Fatal("cycle was not stopped after the grace period")
	}
}
