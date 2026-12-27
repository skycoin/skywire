// Package cxosub pkg/cxo/cxosub/walk_lock_test.go c2-net-cxo
package cxosub

import (
	"testing"
	"time"
)

// A Walk callback that asked for the sync time while a sync waited to store
// its snapshot blocked for good, and Status then blocked the whole manager.
func TestWalkCallbackDuringSync(t *testing.T) {
	m := NewManager(Deps{}, 0)
	f := newManagedFeed()
	f.snapshot = map[string][]byte{"a/b": {1}}
	m.feeds[FeedTPDMetrics] = f

	done := make(chan struct{})
	go func() {
		defer close(done)
		m.Walk(FeedTPDMetrics, "a/", func(path string, _ []byte) bool {
			go func() {
				f.snapMu.Lock()
				f.snapshot = map[string][]byte{"a/b": {2}}
				f.snapMu.Unlock()
			}()
			time.Sleep(50 * time.Millisecond) // the writer is waiting by now
			m.SyncedAt(FeedTPDMetrics, path)
			m.Status()
			return true
		})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Walk and a sync wait for each other")
	}
}
