// Package writebehind pkg/writebehind/writebehind.go c0-com-util
// Write behind for sequential writes to a file on a peer, where each write
// costs a round trip. The pty fs FUSE mount and the Android document provider share it.
package writebehind

import (
	"sync"
)

// A sequential writer would wait one round trip per write, so the Writer
// sends Chunk sized pieces in the background, growing the bytes in flight up
// to WindowMax while the writes stay sequential.
const (
	Chunk     = 256 << 10
	WindowMax = 8 << 20
)

// part is one chunk being written to the peer in the background.
type part struct {
	size int64
	err  error
	done chan struct{}
}

// Writer collects sequential writes into chunks and keeps several of them in
// flight. A write that fails is reported by the next WriteAt or Flush.
type Writer struct {
	// write writes all of b at off. It must be safe to call from several goroutines.
	write func(b []byte, off int64) (int, error)

	mu       sync.Mutex
	buf      []byte  // bytes not yet sent, for the range starting at bufOff
	bufOff   int64   // offset of buf
	parts    []*part // in flight, in the order sent
	inFlight int64   // bytes in parts
	window   int64   // bytes allowed in flight
	err      error   // first failed write, kept until the file is closed
}

// New returns a Writer over write, which writes all of b at off.
func New(write func(b []byte, off int64) (int, error)) *Writer {
	return &Writer{write: write}
}

// WriteAt takes b for writing at off and returns before the peer has it. A
// write that does not continue the previous one waits for every earlier write.
func (w *Writer) WriteAt(b []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.waitDone(); err != nil {
		return 0, err
	}
	if off != w.bufOff+int64(len(w.buf)) {
		if err := w.drain(); err != nil {
			return 0, err
		}
		w.window = 0
		w.bufOff = off
	}
	w.buf = append(w.buf, b...)
	for len(w.buf) >= Chunk {
		if err := w.send(Chunk); err != nil {
			return 0, err
		}
	}
	return len(b), nil
}

// Flush sends the bytes held back, waits for every write in flight and
// returns the first error. The error stays, so a later Flush returns it too.
func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.drain()
}

// drain sends buf and waits for all parts. w.mu is held.
func (w *Writer) drain() error {
	if w.err == nil && len(w.buf) > 0 {
		_ = w.send(len(w.buf)) //nolint:errcheck // the error is in w.err
	}
	for len(w.parts) > 0 {
		w.partWait()
	}
	w.buf = w.buf[:0]
	return w.err
}

// send starts writing the first n bytes of buf, first waiting until the
// window has room for them. w.mu is held.
func (w *Writer) send(n int) error {
	w.window = min(max(w.window*2, Chunk), WindowMax)
	for len(w.parts) > 0 && w.inFlight+int64(n) > w.window {
		w.partWait()
	}
	if w.err != nil {
		return w.err
	}
	b := make([]byte, n)
	copy(b, w.buf)
	off := w.bufOff
	w.buf = append(w.buf[:0], w.buf[n:]...)
	w.bufOff += int64(n)

	p := &part{size: int64(n), done: make(chan struct{})}
	w.parts = append(w.parts, p)
	w.inFlight += p.size
	go func() {
		defer close(p.done)
		_, p.err = w.write(b, off)
	}()
	return nil
}

// partWait waits for the oldest part and records its error. w.mu is held.
func (w *Writer) partWait() {
	p := w.parts[0]
	<-p.done
	w.parts = w.parts[1:]
	w.inFlight -= p.size
	if p.err != nil && w.err == nil {
		w.err = p.err
	}
}

// waitDone collects the parts already finished without waiting for the rest,
// so a failure shows on the next call. w.mu is held.
func (w *Writer) waitDone() error {
	for len(w.parts) > 0 {
		select {
		case <-w.parts[0].done:
			w.partWait()
		default:
			return w.err
		}
	}
	return w.err
}
