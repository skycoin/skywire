package node

import (
	"testing"
	"time"
)

// TestReceivedRootUnblocksOnConnClose checks that receivedRoot returns when the conn
// closes while the feeds loop is stalled, so the Conn does not leak.
func TestReceivedRootUnblocksOnConnClose(t *testing.T) {
	n := &nodeFeeds{
		rrq:    make(chan connRoot), // unbuffered + never drained → the send blocks
		closeq: make(chan struct{}), // node stays UP (n.closeq must NOT be what saves us)
	}
	c := &Conn{closeq: make(chan struct{})}

	done := make(chan struct{})
	go func() {
		n.receivedRoot(c, nil) // parks on the blocked rrq send
		close(done)
	}()

	// Ensure it's actually parked on the send before we close the conn.
	select {
	case <-done:
		t.Fatal("receivedRoot returned before the conn closed — the send did not block as the test intends")
	case <-time.After(50 * time.Millisecond):
	}

	// Closing the connection (idle watchdog / peer drop) must unblock receiveMsg.
	close(c.closeq)

	select {
	case <-done:
		// good: the conn's receiveMsg unblocked and can now return → Conn reaped
	case <-time.After(2 * time.Second):
		t.Fatal("receivedRoot did not unblock when the conn closed — CXO conn leak regression")
	}
}
