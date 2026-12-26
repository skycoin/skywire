// Package transport pkg/transport/lock_watchdog.go c2-net-transport
package transport

import (
	"runtime"
	"time"
)

// Lock watchdog tunables. If tm.mx cannot be read-locked within lockStallThreshold, it logs
// loudly with a goroutine dump until the lock frees.
const (
	lockWatchdogInterval = 30 * time.Second
	lockStallThreshold   = 20 * time.Second
)

// serveLockWatchdog periodically probes tm.mx and screams if it is stuck.
// Started as one of the Serve goroutines; exits on ctx cancel.
func (tm *Manager) serveLockWatchdog(done <-chan struct{}) {
	t := time.NewTicker(lockWatchdogInterval)
	defer t.Stop()
	stalledSince := time.Time{}
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		if held, waited := tm.lockProbe(lockStallThreshold); held {
			if stalledSince.IsZero() {
				stalledSince = time.Now().Add(-waited)
			}
			tm.Logger.Errorf(
				"transport-manager lock STUCK for >%s (since ~%s): a holder of tm.mx has not released it — "+
					"the transport map is frozen and every reader/writer is blocked behind it. Dumping goroutines:\n%s",
				time.Since(stalledSince).Round(time.Second), stalledSince.Format(time.RFC3339), goroutineDump())
		} else if !stalledSince.IsZero() {
			tm.Logger.Warnf("transport-manager lock recovered after ~%s", time.Since(stalledSince).Round(time.Second))
			stalledSince = time.Time{}
		}
	}
}

// lockProbe reports whether tm.mx could not be read-locked within timeout. A stuck probe
// leaks one goroutine until the lock frees.
func (tm *Manager) lockProbe(timeout time.Duration) (stuck bool, waited time.Duration) {
	got := make(chan struct{})
	start := time.Now()
	go func() {
		tm.mx.RLock()
		tm.mx.RUnlock() //nolint:staticcheck // acquire+release is the probe
		close(got)
	}()
	select {
	case <-got:
		return false, time.Since(start)
	case <-time.After(timeout):
		return true, timeout
	}
}

// goroutineDump returns all goroutine stacks, bounded in size. The stuck lock's holder is in
// it.
func goroutineDump() []byte {
	buf := make([]byte, 1<<20) // 1 MiB cap
	n := runtime.Stack(buf, true)
	return buf[:n]
}
