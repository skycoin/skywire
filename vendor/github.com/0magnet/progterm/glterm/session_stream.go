//go:build unix || js

package glterm

import (
	"io"
	"os"
	"sync"

	"github.com/0magnet/xterm-go/vt"
)

// TabStream is a tab's terminal for a program run in this process without a
// pty, as in a browser, where there is none (StartStream). What is typed
// comes out of Read as the terminal encodes it, and what is written is drawn.
// Nothing stands between them: the program echoes and edits its own input,
// and Ctrl+C reaches it as the byte 3.
type TabStream struct {
	sess *Session
	in   *streamQueue // typed, for the program
	out  *streamQueue // the program's output, for the terminal
}

// Read waits for what is typed, and ends with io.EOF once the tab is closed.
func (t *TabStream) Read(p []byte) (int, error) { return t.in.read(p) }

// Write draws p in the tab.
func (t *TabStream) Write(p []byte) (int, error) { return t.out.write(p) }

// WriteString draws s in the tab.
func (t *TabStream) WriteString(s string) (int, error) { return t.out.write([]byte(s)) }

// Size is the tab's size in cells.
func (t *TabStream) Size() (cols, rows int) {
	t.sess.Lock()
	defer t.sess.Unlock()
	return t.sess.Term.Cols(), t.sess.Term.Rows()
}

// SurfaceOpen takes over the tab's area, as TabSurfaceOpen does for a
// program on a pty.
func (t *TabStream) SurfaceOpen() (*TabSurface, error) { return t.sess.surfaceOpen() }

// StartStream runs fn in this process in a terminal of cols by rows with no
// pty, for a program with no binary to start where there are no ptys either.
// fn gets the tab's TabStream, and a hangup on sig when the tab is closed.
// The session is done when fn has returned.
func StartStream(fn func(t *TabStream, sig <-chan os.Signal) int, cols, rows int) (*Session, error) {
	o := vt.NewOptions()
	o.Scrollback = 5000
	o.XTVersion = "progterm-gl"
	s := &Session{Term: vt.NewTerminal(o), done: make(chan struct{})}
	s.Term.Resize(cols, rows)

	t := &TabStream{sess: s, in: streamQueueNew(false), out: streamQueueNew(true)}
	sig := make(chan os.Signal, 4)
	s.pty, s.hangup, s.programEnded = streamWindowEnd{t}, sig, make(chan struct{})
	s.commandMarksWatch()
	s.Term.OnData = func(d string) { s.pty.WriteString(d) } //nolint:errcheck,gosec // a closed tab drops what is typed
	go func() {
		fn(t, sig)
		close(s.programEnded)
		t.out.close()
	}()
	go s.read()
	return s, nil
}

// streamWindowEnd is the window's end of a TabStream: it reads what the
// program wrote and writes what was typed.
type streamWindowEnd struct{ t *TabStream }

func (e streamWindowEnd) Read(p []byte) (int, error)        { return e.t.out.read(p) }
func (e streamWindowEnd) Write(p []byte) (int, error)       { return e.t.in.write(p) }
func (e streamWindowEnd) WriteString(s string) (int, error) { return e.t.in.write([]byte(s)) }
func (e streamWindowEnd) Close() error                      { e.t.in.close(); e.t.out.close(); return nil }

// streamQueueLimit is how many bytes a streamQueue holds: far more than is
// typed ahead, and enough output that a writer seldom waits.
const streamQueueLimit = 1 << 20

// streamQueue carries bytes one way between a TabStream's ends. A write of
// what is typed never waits, as the window's input must not, and drops what
// does not fit; a write of output waits for room.
type streamQueue struct {
	mu     sync.Mutex
	more   *sync.Cond
	buf    []byte
	closed bool
	wait   bool // writes wait for room rather than drop
}

func streamQueueNew(wait bool) *streamQueue {
	q := &streamQueue{wait: wait}
	q.more = sync.NewCond(&q.mu)
	return q
}

func (q *streamQueue) read(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.buf) == 0 && !q.closed {
		q.more.Wait()
	}
	if len(q.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(p, q.buf)
	if q.buf = q.buf[n:]; len(q.buf) == 0 {
		q.buf = nil
	}
	q.more.Broadcast()
	return n, nil
}

func (q *streamQueue) write(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.wait && !q.closed && len(q.buf) > 0 && len(q.buf)+len(p) > streamQueueLimit {
		q.more.Wait()
	}
	if q.closed {
		return 0, io.ErrClosedPipe
	}
	if len(q.buf)+len(p) <= streamQueueLimit || q.wait {
		q.buf = append(q.buf, p...)
		q.more.Broadcast()
	}
	return len(p), nil
}

func (q *streamQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.more.Broadcast()
	q.mu.Unlock()
}
