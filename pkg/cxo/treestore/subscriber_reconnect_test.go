// Tests the reconnect watchdog (#2713) alone, without dmsg. Connect fails fast here, so they
// count reconnectAttempts instead of successes.

package treestore

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/logging"
)

func newReconnectTestSubscriber(t *testing.T) *Subscriber {
	t.Helper()
	// No DMSG, so Connect fails fast. We test the decision to call it.
	cfg := node.NewConfig()
	cxoNode, err := node.NewNode(cfg)
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	t.Cleanup(func() { _ = cxoNode.Close() }) //nolint:errcheck

	s := &Subscriber{
		log:                logging.MustGetLogger("treestore-sub-reconnect-test"),
		cxoNode:            cxoNode,
		cache:              make(map[string][]byte),
		rootObservedSignal: make(chan struct{}),
		reconnectStop:      make(chan struct{}),
	}
	// Populate publisherPK so the watchdog has somewhere to dial.
	pk, _ := cipher.GenerateKeyPair()
	s.publisherPK.Store(&pk)
	return s
}

// waitFor polls cond every 5ms and fails the test on timeout.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func TestReconnectWatchdog_SkipsWhenNoActivityEver(t *testing.T) {
	// lastUpdateNs 0 means no Root yet, so the watchdog must not churn a new subscription.
	s := newReconnectTestSubscriber(t)
	if got := s.lastUpdateNs.Load(); got != 0 {
		t.Fatalf("expected zero lastUpdateNs at start, got %d", got)
	}
	go s.runReconnectWatchdogWith(10*time.Millisecond, 50*time.Millisecond)
	defer close(s.reconnectStop)
	time.Sleep(100 * time.Millisecond)
	if got := s.reconnectAttempts.Load(); got != 0 {
		t.Errorf("expected 0 reconnect attempts when lastUpdate==0, got %d", got)
	}
}

// A kicked re-Connect that failed used to wait for the quiet threshold. The
// new conn can be closed under it, right after the old one was dropped.
func TestReconnectWatchdog_RetriesAfterFailedKick(t *testing.T) {
	s := newReconnectTestSubscriber(t) // every Connect fails
	s.reconnectKick = make(chan struct{}, 1)
	go s.runReconnectWatchdogWith(time.Hour, time.Hour)
	defer close(s.reconnectStop)

	kickWatchdog(s)
	waitFor(t, 10*time.Second, "a retry after the failed kick", func() bool { return s.reconnectAttempts.Load() >= 3 })
	time.Sleep(5 * time.Second)
	if got := s.reconnectAttempts.Load(); got != 1+reconnectKickRetries {
		t.Fatalf("attempts = %d, want the kick and %d retries", got, reconnectKickRetries)
	}
}

func TestReconnectWatchdog_SkipsWhenRecent(t *testing.T) {
	// lastUpdateNs recent (within threshold) — feed is healthy, no
	// reconnect needed.
	s := newReconnectTestSubscriber(t)
	s.lastUpdateNs.Store(time.Now().UnixNano())
	go s.runReconnectWatchdogWith(10*time.Millisecond, 500*time.Millisecond)
	defer close(s.reconnectStop)
	time.Sleep(60 * time.Millisecond)
	if got := s.reconnectAttempts.Load(); got != 0 {
		t.Errorf("expected 0 reconnect attempts on healthy feed, got %d", got)
	}
}

func TestReconnectWatchdog_FiresWhenQuiet(t *testing.T) {
	// lastUpdateNs older than quietThreshold — watchdog should trigger
	// a Connect attempt on its next tick.
	s := newReconnectTestSubscriber(t)
	// 100 ms in the past, threshold is 30 ms → quiet.
	s.lastUpdateNs.Store(time.Now().Add(-100 * time.Millisecond).UnixNano())

	go s.runReconnectWatchdogWith(10*time.Millisecond, 30*time.Millisecond)
	defer close(s.reconnectStop)

	waitFor(t, 200*time.Millisecond, "first reconnect attempt", func() bool {
		return s.reconnectAttempts.Load() >= 1
	})
}

func TestReconnectWatchdog_RetriesEveryTickWhileStillQuiet(t *testing.T) {
	// The watchdog keeps retrying each tick while quiet, as the publisher may take seconds to
	// return after a restart.
	s := newReconnectTestSubscriber(t)
	s.lastUpdateNs.Store(time.Now().Add(-1 * time.Second).UnixNano())

	go s.runReconnectWatchdogWith(10*time.Millisecond, 30*time.Millisecond)
	defer close(s.reconnectStop)

	waitFor(t, 500*time.Millisecond, "multiple reconnect attempts", func() bool {
		return s.reconnectAttempts.Load() >= 3
	})
}

func TestReconnectWatchdog_StopsOnReconnectStopClosed(t *testing.T) {
	// Closing reconnectStop must terminate the watchdog goroutine
	// cleanly. Verifies the Close() path doesn't leak goroutines.
	s := newReconnectTestSubscriber(t)
	s.lastUpdateNs.Store(time.Now().Add(-1 * time.Second).UnixNano())

	done := make(chan struct{})
	go func() {
		s.runReconnectWatchdogWith(10*time.Millisecond, 30*time.Millisecond)
		close(done)
	}()
	// Let the watchdog fire at least once so we know the goroutine
	// is alive.
	waitFor(t, 200*time.Millisecond, "watchdog warmed up", func() bool {
		return s.reconnectAttempts.Load() >= 1
	})
	close(s.reconnectStop)
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("watchdog goroutine did not exit within 200ms of reconnectStop close")
	}
}

func TestReconnectWatchdog_StopsRetryingWhileActivityContinues(t *testing.T) {
	// While activity keeps bumping lastUpdateNs, the watchdog must stay hands off.
	s := newReconnectTestSubscriber(t)
	s.lastUpdateNs.Store(time.Now().Add(-1 * time.Second).UnixNano())

	go s.runReconnectWatchdogWith(10*time.Millisecond, 100*time.Millisecond)
	defer close(s.reconnectStop)

	// Quiet feed → the watchdog fires at least once.
	waitFor(t, 300*time.Millisecond, "initial reconnect attempts", func() bool {
		return s.reconnectAttempts.Load() >= 1
	})

	// Bump every 20ms, well under the 100ms quiet threshold.
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			s.lastUpdateNs.Store(time.Now().UnixNano())
			time.Sleep(20 * time.Millisecond)
		}
	}()

	// Take the baseline only after one full quiet window of activity, or a late tick can fire
	// once more and fail the test.
	time.Sleep(150 * time.Millisecond) // > 100ms quiet threshold
	stableAt := s.reconnectAttempts.Load()

	time.Sleep(300 * time.Millisecond) // ~30 more ticks, ~15 bumps
	close(stop)
	<-done
	if got := s.reconnectAttempts.Load(); got != stableAt {
		t.Errorf("expected no new reconnect attempts under continuous activity: was %d, now %d", stableAt, got)
	}
}

// Race check for the atomic fields between the watchdog and a simulated handleRootFilled.
func TestReconnectWatchdog_RaceCleanUnderConcurrentBumps(t *testing.T) {
	s := newReconnectTestSubscriber(t)
	s.lastUpdateNs.Store(time.Now().Add(-1 * time.Second).UnixNano())

	go s.runReconnectWatchdogWith(5*time.Millisecond, 20*time.Millisecond)
	defer close(s.reconnectStop)

	var bumps atomic.Int64
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			s.lastUpdateNs.Store(time.Now().UnixNano())
			bumps.Add(1)
			time.Sleep(time.Millisecond)
		}
	}()
	time.Sleep(100 * time.Millisecond)
	close(stop)
	// No assertion on counts — `go test -race` is the actual judge.
	// We just want bumps to have happened so the race window is open.
	if bumps.Load() == 0 {
		t.Fatal("bumper goroutine never ran")
	}
}
