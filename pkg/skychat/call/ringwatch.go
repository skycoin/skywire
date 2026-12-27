// Package call pkg/skychat/call/ringwatch.go c3-app-chat
package call

import (
	"net"
	"sync"
)

// ringWatchBuf bounds one watching read, which only gets a hangup frame or the first media
// bytes.
const ringWatchBuf = 2048

// ringWatch notices a caller giving up mid ring. Its blocked Read cannot be interrupted on
// some carriers, so it stays sole reader and hands answered bytes to the session.
type ringWatch struct {
	net.Conn

	// gone is closed when the caller gave up before we answered.
	gone chan struct{}
	// handed is closed once the watching read has returned and the conn is
	// the session's to read.
	handed chan struct{}

	mu       sync.Mutex
	answered bool
	pending  []byte // what the watching read took, owed to the session
}

// watchRing starts watching conn and returns the wrapper the rest of the call
// must use in its place.
func watchRing(conn net.Conn) *ringWatch {
	w := &ringWatch{Conn: conn, gone: make(chan struct{}), handed: make(chan struct{})}
	go w.watch()
	return w
}

func (w *ringWatch) watch() {
	buf := make([]byte, ringWatchBuf)
	// Drop the error. Before an answer any result means the caller is gone, and later the
	// session sees it itself.
	n, _ := w.Conn.Read(buf) //nolint:errcheck // deliberately dropped, per the comment above
	w.mu.Lock()
	answered := w.answered
	if answered && n > 0 {
		w.pending = buf[:n]
	}
	w.mu.Unlock()
	close(w.handed)
	if !answered {
		close(w.gone)
	}
}

// answer marks the call accepted, so what the watch reads now belongs to the session.
func (w *ringWatch) answer() {
	w.mu.Lock()
	w.answered = true
	w.mu.Unlock()
}

// Read waits for the watching read to finish, since two readers would split a media frame.
// It then returns those bytes and passes through.
func (w *ringWatch) Read(p []byte) (int, error) {
	<-w.handed
	w.mu.Lock()
	if len(w.pending) > 0 {
		n := copy(p, w.pending)
		w.pending = w.pending[n:]
		w.mu.Unlock()
		return n, nil
	}
	w.mu.Unlock()
	return w.Conn.Read(p)
}
