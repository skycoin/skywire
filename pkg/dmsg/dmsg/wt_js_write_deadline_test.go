//go:build js && wasm

// Package dmsg pkg/dmsg/dmsg/wt_js_write_deadline_test.go c1-net-dmsg
//
// covers wtConnJS write deadlines. writer.write resolves only once the peer drains, so the
// deadline must abort the writer.
package dmsg

import (
	"errors"
	"net"
	"syscall/js"
	"testing"
	"time"
)

// stalledWriter is a writer whose write settles only when abort rejects it, as
// https://streams.spec.whatwg.org/#writablestreamdefaultwriter-abort requires.
const stalledWriter = `(() => {
	let rejectPending = null;
	let aborted = false;
	return {
		write: () => new Promise((_resolve, reject) => { rejectPending = reject; }),
		abort: () => {
			aborted = true;
			if (rejectPending) { rejectPending(new Error("aborted")); }
			return Promise.resolve();
		},
		aborted: () => aborted,
	};
})()`

const instantWriter = `(() => {
	let aborted = false;
	return {
		write: () => Promise.resolve(),
		abort: () => { aborted = true; return Promise.resolve(); },
		aborted: () => aborted,
	};
})()`

func TestWTConnJSWriteDeadlineAbortsAStalledWrite(t *testing.T) {
	writer := js.Global().Call("eval", stalledWriter)
	c := &wtConnJS{writer: writer, notify: make(chan struct{})}

	if err := c.SetDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		for {
			// The first write is queued. The stall shows in a later one.
			if _, err := c.Write([]byte("hello")); err != nil {
				done <- err
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	select {
	case err := <-done:
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("want a net.Error that reports Timeout, got %v (%T)", err, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Write never returned, so the write deadline did not bound it")
	}

	for range 100 {
		if writer.Call("aborted").Bool() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the deadline did not abort the writer")
}

// TestWTConnJSSetDeadlineSetsBothHalves guards the regression this fixes, where
// SetDeadline forwarded to SetReadDeadline only and left writes unbounded.
func TestWTConnJSSetDeadlineSetsBothHalves(t *testing.T) {
	c := &wtConnJS{notify: make(chan struct{})}
	want := time.Now().Add(time.Minute)
	if err := c.SetDeadline(want); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	c.mu.Lock()
	gotRead, gotWrite := c.rDeadline, c.wDeadline
	c.mu.Unlock()
	if !gotRead.Equal(want) {
		t.Errorf("read deadline = %v, want %v", gotRead, want)
	}
	if !gotWrite.Equal(want) {
		t.Errorf("write deadline = %v, want %v", gotWrite, want)
	}
}

// TestWTConnJSWriteUnderDeadlineSucceeds checks that an armed deadline that does
// not elapse leaves the write alone and does not abort the writer.
func TestWTConnJSWriteUnderDeadlineSucceeds(t *testing.T) {
	writer := js.Global().Call("eval", instantWriter)
	c := &wtConnJS{writer: writer, notify: make(chan struct{})}
	if err := c.SetWriteDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	n, err := c.Write([]byte("hello"))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != 5 {
		t.Errorf("wrote %d bytes, want 5", n)
	}
	if writer.Call("aborted").Bool() {
		t.Error("a write that beat its deadline aborted the writer")
	}
}

// TestWTConnJSWritePastDeadlineFailsFast covers an already elapsed deadline,
// which must not reach writer.write at all.
func TestWTConnJSWritePastDeadlineFailsFast(t *testing.T) {
	writer := js.Global().Call("eval", stalledWriter)
	c := &wtConnJS{writer: writer, notify: make(chan struct{})}
	if err := c.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	var ne net.Error
	if _, err := c.Write([]byte("hello")); !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("want a timeout error, got %v (%T)", err, err)
	}
}

// slowWriter takes 5 ms per write and records what it got.
const slowWriter = `(() => {
	let writes = 0, bytes = [], closed = -1;
	return {
		write: (b) => new Promise((resolve) => setTimeout(() => { writes++; bytes.push(...b); resolve(); }, 5)),
		abort: () => Promise.resolve(),
		close: () => { closed = bytes.length; },
		writes: () => writes,
		at: (i) => bytes[i],
		length: () => bytes.length,
		closed: () => closed,
	};
})()`

// TestWTConnJSWriteBatches checks that packets written while the browser is busy go out
// together and in order, and that Close sends what is still queued.
func TestWTConnJSWriteBatches(t *testing.T) {
	writer := js.Global().Call("eval", slowWriter)
	c := &wtConnJS{wt: writer, writer: writer, notify: make(chan struct{})}
	const packets, size = 200, 100
	for i := range packets {
		p := make([]byte, size)
		p[0] = byte(i)
		if n, err := c.Write(p); n != size || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for range 200 {
		if writer.Call("closed").Int() >= 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := writer.Call("closed").Int(); got != packets*size {
		t.Fatalf("closed after %d bytes, want %d", got, packets*size)
	}
	for i := range packets {
		if got := writer.Call("at", i*size).Int(); got != i {
			t.Fatalf("packet %d starts with %d", i, got)
		}
	}
	if n := writer.Call("writes").Int(); n > packets/10 {
		t.Errorf("%d packets took %d writes", packets, n)
	}
}

// TestWTConnJSWriteQueueFull checks that a full queue holds Write back until the deadline.
func TestWTConnJSWriteQueueFull(t *testing.T) {
	writer := js.Global().Call("eval", stalledWriter)
	c := &wtConnJS{writer: writer, notify: make(chan struct{})}
	if err := c.SetWriteDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	var total int
	for {
		n, err := c.Write(make([]byte, 32<<10))
		total += n
		if err == nil {
			continue
		}
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("want a timeout error, got %v", err)
		}
		break
	}
	if total > 2*wtWriteQueueMax {
		t.Errorf("queued %d bytes, want at most %d", total, 2*wtWriteQueueMax)
	}
}
