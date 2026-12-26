// Package pty pkg/pty/pty_session.go c3-vis-pty
// ptySession persists a pty across dropped streams. One pump goroutine is the only reader of
// the *Pty, filling a ring so a detached shell never blocks on write.
package pty

import (
	"io"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// ptyRingCap bounds the output buffer, large enough for reattach replay but small enough
// that idle sessions pin little memory.
const ptyRingCap = 256 * 1024

// ptyIO is the subset of *Pty that a ptySession drives. It's an interface so
// the session's pump/follower concurrency can be unit-tested with a fake pty.
type ptyIO interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	SetPtySize(*WinSize) error
	Stop() error
}

// ringBuffer holds the most recent output, overwriting the oldest. It is not safe for
// concurrent use, so ptySession guards it with its mutex.
type ringBuffer struct {
	buf   []byte
	start int // index of the oldest stored byte
	size  int // number of bytes stored, 0..len(buf)
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{buf: make([]byte, capacity)}
}

func (r *ringBuffer) len() int { return r.size }

// write appends p, overwriting the oldest bytes once full.
func (r *ringBuffer) write(p []byte) {
	c := len(r.buf)
	if len(p) >= c {
		// p alone fills/overflows the ring: keep only its last c bytes.
		copy(r.buf, p[len(p)-c:])
		r.start, r.size = 0, c
		return
	}
	w := (r.start + r.size) % c // next write index
	n := copy(r.buf[w:], p)
	if n < len(p) {
		copy(r.buf, p[n:])
	}
	r.size += len(p)
	if r.size > c {
		// Overwrote `over` oldest bytes; advance start past them.
		over := r.size - c
		r.start = (r.start + over) % c
		r.size = c
	}
}

// at copies up to len(dst) bytes stored at ring offset `off` (0 == oldest
// stored byte) into dst, returning the count. Caller guarantees 0 <= off < size.
func (r *ringBuffer) at(off int, dst []byte) int {
	c := len(r.buf)
	avail := r.size - off
	n := min(len(dst), avail)
	idx := (r.start + off) % c
	first := copy(dst, r.buf[idx:min(idx+n, c)])
	if first < n {
		copy(dst[first:n], r.buf[:n-first])
	}
	return n
}

// ptySession wraps a *Pty so followers read by logical offset and detach keeps the shell
// alive. It is safe for concurrent use.
type ptySession struct {
	runAs   *runAs
	id      string
	ownerPK cipher.PubKey
	p       ptyIO

	mu    sync.Mutex
	cond  *sync.Cond
	ring  *ringBuffer
	total int64 // monotonic total bytes ever written by the pump

	followers  int       // number of attached readers
	lastDetach time.Time // when followers last dropped to 0
	closed     bool
	closeErr   error
}

// newPtySession wraps p (which must already be Start()ed) and launches the pump.
func newPtySession(id string, owner cipher.PubKey, p ptyIO) *ptySession {
	s := &ptySession{
		id:      id,
		ownerPK: owner,
		p:       p,
		ring:    newRingBuffer(ptyRingCap),
	}
	s.cond = sync.NewCond(&s.mu)
	go s.pump()
	return s
}

// pump is the only reader of the pty and runs until it errors, so the shell never blocks
// without a follower.
func (s *ptySession) pump() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.p.Read(buf)
		s.mu.Lock()
		if n > 0 {
			s.ring.write(buf[:n])
			s.total += int64(n)
		}
		if err != nil {
			s.closed = true
			s.closeErr = err
			s.cond.Broadcast()
			s.mu.Unlock()
			return
		}
		s.cond.Broadcast()
		s.mu.Unlock()
	}
}

// follow attaches a reader at the current end of the stream without replay. Close it to
// detach.
func (s *ptySession) follow() *sessionReader {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.followers++
	return &sessionReader{s: s, pos: s.total}
}

// followReplay attaches a reader positioned to replay the buffered ring first
// (used on reattach so the client catches up on output produced while detached).
func (s *ptySession) followReplay() *sessionReader {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.followers++
	return &sessionReader{s: s, pos: s.total - int64(s.ring.len())}
}

func (s *ptySession) detach() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.followers > 0 {
		s.followers--
	}
	if s.followers == 0 {
		s.lastDetach = time.Now()
	}
}

// write forwards client input to the pty (stdin).
func (s *ptySession) write(b []byte) (int, error) { return s.p.Write(b) }

// setSize forwards a resize to the pty.
func (s *ptySession) setSize(sz *WinSize) error { return s.p.SetPtySize(sz) }

// isClosed reports whether the pump has exited.
func (s *ptySession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// idleSince reports how long the session has had no followers, or 0 if
// currently attached.
func (s *ptySession) idleSince(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.followers > 0 || s.lastDetach.IsZero() {
		return 0
	}
	return now.Sub(s.lastDetach)
}

// stop kills the shell and unblocks any followers.
func (s *ptySession) stop() error {
	err := s.p.Stop() // makes the pump's Read error out → closes the session
	s.mu.Lock()
	if !s.closed {
		// The pump sets closeErr when Read returns. A nil closeErr gives followers a clean io.EOF,
		// which an intentional stop needs.
		s.closed = true
		s.cond.Broadcast()
	}
	s.mu.Unlock()
	return err
}

// sessionReader is a follower that reads at its own offset and blocks for new bytes. Several
// can follow one session.
type sessionReader struct {
	s    *ptySession
	pos  int64
	once sync.Once // guards Close so a double-detach can't under-count followers
}

// Read blocks until output is available or the session closes. A reader that fell behind the
// ring skips the overwritten gap.
func (r *sessionReader) Read(p []byte) (int, error) {
	s := r.s
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		oldest := s.total - int64(s.ring.len())
		if r.pos < oldest {
			r.pos = oldest // fell behind; skip the overwritten gap
		}
		if r.pos < s.total {
			off := int(r.pos - oldest)
			n := s.ring.at(off, p)
			r.pos += int64(n)
			return n, nil
		}
		if s.closed {
			if s.closeErr != nil && s.closeErr != io.EOF {
				return 0, s.closeErr
			}
			return 0, io.EOF
		}
		s.cond.Wait()
	}
}

// Close detaches this reader and leaves the session running. It is idempotent so that a
// double call does not under-count followers.
func (r *sessionReader) Close() error {
	r.once.Do(r.s.detach)
	return nil
}
