// Pins that onConnInit and onConnInitErr are idempotent, so a second call on a Conn
// cannot close c.initq twice and panic the visor.

package node

import (
	"errors"
	"sync"
	"testing"
)

// newTestNode builds a Node with only the sharded conn maps, for the init signal tests.
func newTestNode() *Node {
	return &Node{
		conns:   newAddrConnMap(),
		pkConns: newPkConnMap(),
	}
}

// newTestConnInitClosed returns a Conn whose init result is already published.
func newTestConnInitClosed(initErr error) *Conn {
	c := &Conn{
		initq:   make(chan struct{}),
		initErr: initErr,
	}
	c.initClosed.Store(true)
	close(c.initq)
	return c
}

func TestNode_OnConnInitErr_SecondCallNoOp(t *testing.T) {
	// With initClosed preset, a second onConnInitErr must return before touching initq,
	// initErr or the conn maps.
	n := newTestNode()
	firstErr := errors.New("first publisher's error")
	c := newTestConnInitClosed(firstErr)

	// Second call. Pre-fix this panicked at the unconditional
	// close(c.initq). Post-fix it must early-return.
	secondErr := errors.New("second caller's error")
	n.onConnInitErr(c, secondErr)

	// initErr must still be the first caller's.
	if c.initErr != firstErr {
		t.Errorf("initErr clobbered by second call: got %v, want %v (guard let the assignment through)", c.initErr, firstErr)
	}
}

func TestNode_OnConnInit_SecondCallNoOp(t *testing.T) {
	// onConnInit also closes c.initq and must respect c.initClosed.
	n := newTestNode()
	c := newTestConnInitClosed(nil)

	// Should be a no-op; absence of panic is the assertion.
	n.onConnInit(c)

	// The conn maps must stay untouched. The guard returns before anything that would
	// nil-deref on a bare Conn.
	if got := n.conns.activeLen(); got != 0 {
		t.Errorf("active conn map mutated past the initClosed guard: len = %d, want 0", got)
	}
	if _, ok := n.pkConns.get(c.peerID); ok {
		t.Errorf("pkConns mutated past the initClosed guard")
	}
}

func TestNode_OnConnInitErr_ConcurrentCallersNoPanic(t *testing.T) {
	// Many concurrent onConnInitErr callers on one Conn. initClosed is preset to avoid
	// c.Address() on the bare Conn, and -race catches an unsynchronized write.
	n := newTestNode()
	c := newTestConnInitClosed(nil)

	const N = 32
	var wg sync.WaitGroup
	wg.Add(N)
	for range N {
		go func() {
			defer wg.Done()
			// Every caller must stop at the guard, or a second close(c.initq) panics.
			n.onConnInitErr(c, errors.New("waiter"))
		}()
	}
	wg.Wait()
	// Reaching this point with no panic is the assertion.
}
