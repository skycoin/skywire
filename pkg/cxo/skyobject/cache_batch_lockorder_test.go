// Package skyobject pkg/cxo/skyobject/cache_batch_lockorder_test.go c2-net-cxo
//
// Pins the lock order of Cache.mx and bbolt's writer lock, which WithBatch can invert.
// It drives the deadlocking interleaving directly.
package skyobject

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/data"
)

// lockOrderRounds repeats the staged round, since it relies on two short sleeps.
const lockOrderRounds = 5

// lockOrderWatchdog bounds the run, only to tell slow CI from blocked forever.
const lockOrderWatchdog = 30 * time.Second

// TestWithBatch_DoesNotInvertCacheAndWriterLocks fails (by watchdog) if
// WithBatch ever again takes bbolt's writer lock before Cache.mx.
func TestWithBatch_DoesNotInvertCacheAndWriterLocks(t *testing.T) {
	// An on-disk container: the in-memory CXDS has no writer lock, so
	// the inversion this guards against cannot exist there.
	conf := NewConfig()
	conf.InMemoryDB = false
	conf.DBPath = filepath.Join(t.TempDir(), "db")

	c, err := NewContainer(conf)
	if err != nil {
		t.Fatalf("NewContainer: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range lockOrderRounds {
			lockOrderRound(t, c, i)
		}
	}()

	select {
	case <-done:
	case <-time.After(lockOrderWatchdog):
		// No Close here, since wedged goroutines hold the bbolt writer and Close would hang.
		t.Fatalf("deadlock: WithBatch and a concurrent Cache.Get are waiting on each other "+
			"(Cache.mx vs the bbolt writer) — %s elapsed with rounds unfinished", lockOrderWatchdog)
	}

	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// lockOrderRound holds the writer, queues WithBatch for it, then a Get that holds
// Cache.mx. WithBatch must queue first, or the old cycle does not happen.
func lockOrderRound(t *testing.T, c *Container, round int) {
	t.Helper()

	// A key on disk but not cached, so Get reaches bbolt. It is fresh each round.
	key := cipher.SumSHA256([]byte(fmt.Sprintf("lock-order-probe-%d", round)))
	if _, err := c.DB().CXDS().Set(key, []byte("probe"), 1); err != nil {
		t.Errorf("seed CXDS: %v", err)
		return
	}

	var wg sync.WaitGroup
	holding, release := make(chan struct{}), make(chan struct{})

	// (a) Occupy the writer lock so (b) and (c) both have to wait.
	wg.Go(func() {
		err := c.DB().CXDS().RunBatch(func(_ data.CXDS) error {
			close(holding)
			<-release
			return nil
		})
		if err != nil {
			t.Errorf("holder RunBatch: %v", err)
		}
	})
	<-holding

	// (b) The publisher's batch. Queues on the writer first, so it is
	// the one that gets it.
	wg.Go(func() {
		err := c.WithBatch(func() error {
			k := cipher.SumSHA256([]byte(fmt.Sprintf("lock-order-batch-%d", round)))
			_, err := c.Set(k, []byte("batched"), 1)
			return err
		})
		if err != nil {
			t.Errorf("WithBatch: %v", err)
		}
	})
	// Nothing signals "blocked on the writer", so wait. Too short only weakens the round and
	// cannot cause a false failure.
	time.Sleep(100 * time.Millisecond)

	// (c) The cache reader. inc != 0 makes it a read-modify-write, which
	// bbolt serves from a write tx — so it parks with Cache.mx held.
	wg.Go(func() {
		// The returned value and error don't matter — the locks this
		// call takes on its way to bbolt are the whole point.
		_, _, _ = c.Get(key, 1) //nolint:errcheck,gosec // see above
	})
	time.Sleep(100 * time.Millisecond)

	close(release)
	wg.Wait()
}
