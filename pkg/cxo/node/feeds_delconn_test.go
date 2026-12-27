package node

import (
	"sync"
	"testing"
	"time"

	"github.com/skycoin/skycoin/src/cipher"
)

// TestNodeFeeds_DelConn_NonBlocking checks that delConn never blocks with no actor
// draining, far past the 512 old buffer slots. Run with -race to exercise delcMu.
func TestNodeFeeds_DelConn_NonBlocking(t *testing.T) {
	n := &nodeFeeds{delcwake: make(chan struct{}, 1)}

	const (
		goroutines = 8
		perG       = 2500
		total      = goroutines * perG // 20000 >> the old 512 buffer
	)

	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for range goroutines {
			wg.Go(func() {
				for range perG {
					n.delConn(&Conn{})
				}
			})
		}
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("delConn blocked under backlog — non-blocking enqueue regressed")
	}

	n.delcMu.Lock()
	got := len(n.delcQueue)
	n.delcMu.Unlock()
	if got != total {
		t.Fatalf("queued %d connections, want %d (nothing blocked or dropped)", got, total)
	}
}

// TestNodeFeeds_DrainDelConn_RemovesFromAllFeeds checks that the drain removes a conn
// from every feed.
func TestNodeFeeds_DrainDelConn_RemovesFromAllFeeds(t *testing.T) {
	n := &nodeFeeds{delcwake: make(chan struct{}, 1)}
	n.fs = make(map[cipher.PubKey]*nodeFeed)

	feeds := []cipher.PubKey{{}, {1}, {2}, {3}}
	c := &Conn{}
	for _, pk := range feeds {
		nf := newNodeFeed(n, pk)
		nf.cs[c] = struct{}{}
		n.fs[pk] = nf
	}

	n.delConn(c)
	drainAll(n)

	for _, pk := range feeds {
		if n.fs[pk].hasConn(c) {
			t.Fatalf("connection not removed from feed %x after drain", pk)
		}
	}
}

// TestNodeFeeds_DrainDelConn_BatchesAndConverges checks that a backlog over batchMax is
// fully drained across several passes.
func TestNodeFeeds_DrainDelConn_BatchesAndConverges(t *testing.T) {
	n := &nodeFeeds{delcwake: make(chan struct{}, 1)}
	n.fs = map[cipher.PubKey]*nodeFeed{{}: newNodeFeed(n, cipher.PubKey{})}

	const total = 1000 // > batchMax (256)
	for range total {
		n.delConn(&Conn{})
	}

	passes := 0
	for {
		n.delcMu.Lock()
		empty := len(n.delcQueue) == 0
		n.delcMu.Unlock()
		if empty {
			break
		}
		n.drainDelConn()
		passes++
		if passes > total {
			t.Fatal("drain did not converge")
		}
	}
	if passes < 2 {
		t.Fatalf("expected multiple bounded drain passes for %d > batchMax, got %d", total, passes)
	}
}

// drainAll runs drainDelConn until the queue is empty (no actor running
// in these unit tests).
func drainAll(n *nodeFeeds) {
	for {
		n.delcMu.Lock()
		empty := len(n.delcQueue) == 0
		n.delcMu.Unlock()
		if empty {
			return
		}
		n.drainDelConn()
	}
}
