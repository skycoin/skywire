// Tests that framedConn.WriteFrameDeadline bounds writes, so a hung peer cannot pin /message
// and, through writeMu, every later send to that peer.

package commands

import (
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/skychat/message"
)

func TestFramedConn_WriteFrameDeadline_TimesOutOnStalledPeer(t *testing.T) {
	// net.Pipe is unbuffered and honors write deadlines, so an unread write blocks until timeout.
	srvSide, cliSide := net.Pipe()
	defer cliSide.Close() //nolint:errcheck,gosec
	defer srvSide.Close() //nolint:errcheck,gosec
	// Don't drain srvSide — that's the whole point.

	c := message.NewConn(cliSide)

	const timeout = 100 * time.Millisecond
	start := time.Now()
	err := c.WriteFrameDeadline([]byte("hello"), timeout)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatalf("WriteFrameDeadline against an undrained peer: want timeout error, got nil")
	}
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Errorf("WriteFrameDeadline err = %v (Timeout()=%v); want net.Error with Timeout()==true", err, ne != nil && ne.Timeout())
	}
	if elapsed < timeout {
		t.Errorf("WriteFrameDeadline returned in %v (before %v deadline) — deadline did not bound the write", elapsed, timeout)
	}
	if elapsed > timeout+500*time.Millisecond {
		// Allow scheduler slop but flag a really late return so the
		// deadline machinery isn't silently broken.
		t.Errorf("WriteFrameDeadline returned %v after the %v deadline — net.Conn.SetWriteDeadline appears not to bound this transport", elapsed-timeout, timeout)
	}
}

func TestFramedConn_WriteFrameDeadline_DeadlineResetForNextCaller(t *testing.T) {
	// A call after a timed-out write must not inherit the expired deadline. This needs real TCP,
	// as net.Pipe cannot drain concurrently the way TCP does.
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer lis.Close() //nolint:errcheck,gosec

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, aErr := lis.Accept()
		if aErr != nil {
			return
		}
		accepted <- conn
	}()

	cli, err := net.Dial("tcp", lis.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close() //nolint:errcheck,gosec
	srv := <-accepted
	defer srv.Close() //nolint:errcheck,gosec

	c := message.NewConn(cli)

	// Time out the first call at once, to show that neither later write path inherits the deadline.

	// One frame may not fill the TCP send buffer, so a short timeout hits once the buffer is full.
	largePayload := make([]byte, 64*1024)
	for i := range largePayload {
		largePayload[i] = 'x'
	}

	// Cap the loop so a kernel with a large buffer does not spin forever.
	const maxWrites = 64
	var lastErr error
	var lastWasTimeout bool
	for range maxWrites {
		err := c.WriteFrameDeadline(largePayload, 50*time.Millisecond)
		if err != nil {
			lastErr = err
			var ne net.Error
			lastWasTimeout = errors.As(err, &ne) && ne.Timeout()
			break
		}
	}
	if lastErr == nil {
		t.Skip("Could not stall the TCP send buffer within bounded write loop; this kernel/buffer combination doesn't reproduce the deadline path")
	}
	if !lastWasTimeout {
		// A non-timeout error still proves no wedge, so skip the reset check.
		t.Logf("first-blocking-write returned non-timeout: %v — deadline still bounded the call, but skipping reset check on this kernel", lastErr)
		return
	}

	// Now drain srv to free the buffer.
	go func() {
		buf := make([]byte, 16*1024)
		for {
			if _, err := srv.Read(buf); err != nil {
				return
			}
		}
	}()
	// Give the drainer a moment to release pressure.
	time.Sleep(50 * time.Millisecond)

	// A plain WriteFrame must succeed because WriteFrameDeadline reset the deadline to zero.
	if err := c.WriteFrame([]byte("after-reset")); err != nil {
		t.Errorf("plain WriteFrame after deadline-bounded timeout: got %v, want nil (deadline reset should leave the conn unbounded for subsequent calls)", err)
	}
}

// recordingConn records every SetWriteDeadline argument and passes it on, or the inner Write
// would block forever.
type recordingConn struct {
	net.Conn
	mu        sync.Mutex
	deadlines []time.Time
}

func (r *recordingConn) SetWriteDeadline(t time.Time) error {
	r.mu.Lock()
	r.deadlines = append(r.deadlines, t)
	r.mu.Unlock()
	return r.Conn.SetWriteDeadline(t)
}

// TestFramedConn_WriteFrameDeadline_SetsAndResets checks that each call sets a deadline and
// then clears it with time.Time{}, whether or not the write succeeds.
func TestFramedConn_WriteFrameDeadline_SetsAndResets(t *testing.T) {
	srv, cli := net.Pipe()
	defer srv.Close() //nolint:errcheck,gosec
	defer cli.Close() //nolint:errcheck,gosec

	rc := &recordingConn{Conn: cli}
	c := message.NewConn(rc)

	// The write times out because srv is not drained. Only the deadline calls matter here.
	_ = c.WriteFrameDeadline([]byte("ping"), 50*time.Millisecond) //nolint:errcheck

	rc.mu.Lock()
	defer rc.mu.Unlock()
	if len(rc.deadlines) < 2 {
		t.Fatalf("WriteFrameDeadline made %d SetWriteDeadline calls; want >=2 (set + reset)", len(rc.deadlines))
	}
	// First call: non-zero deadline ~50ms in the future.
	if rc.deadlines[0].IsZero() {
		t.Errorf("first SetWriteDeadline arg was zero-time; want a future deadline ~now+timeout")
	}
	// Last call: time.Time{} reset.
	last := rc.deadlines[len(rc.deadlines)-1]
	if !last.IsZero() {
		t.Errorf("last SetWriteDeadline arg was %v; want time.Time{} (the 'no deadline' sentinel) so subsequent calls don't inherit an expired deadline", last)
	}
}
