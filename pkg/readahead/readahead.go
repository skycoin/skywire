// Package readahead pkg/readahead/readahead.go c0-com-util
// Read ahead for sequential reads of a file on a peer, where each read costs
// a round trip. The pty fs FUSE mount and the Android document provider share it.
package readahead

import (
	"context"
	"errors"
	"io"
	"sync"
)

// A sequential reader waits one round trip per read, so the Reader reads
// further ahead in Chunk sized pieces, growing the window up to WindowMax
// while the reads stay sequential.
const (
	Chunk     = 256 << 10
	WindowMax = 8 << 20
)

// part is one chunk read from the peer in the background.
type part struct {
	off  int64
	buf  []byte
	n    int
	err  error
	done chan struct{}
}

// Reader serves sequential reads from chunks requested ahead of the reader,
// and passes other reads straight to the peer.
type Reader struct {
	// read reads at off and returns io.EOF at the end, as io.ReaderAt does.
	read func(b []byte, off int64) (int, error)

	mu      sync.Mutex
	parts   []*part // contiguous and ascending
	next    int64   // offset after the last requested chunk
	window  int64   // bytes to keep requested past the reader
	lastEnd int64   // offset after the previous read, to spot sequential reads
	eof     bool
}

// New returns a Reader over read, which reads at an offset and returns io.EOF
// at the end of the file. read must be safe to call from several goroutines.
func New(read func(b []byte, off int64) (int, error)) *Reader {
	return &Reader{read: read}
}

func (r *Reader) reset() {
	r.parts, r.next, r.window, r.eof = nil, 0, 0, false
}

// covers reports whether off lies in the requested chunks.
func (r *Reader) covers(off int64) bool {
	return len(r.parts) > 0 && off >= r.parts[0].off && off < r.next
}

// sequential reports whether a read at off continues the previous reads. The
// Linux kernel sends two FUSE readahead requests at once, so they may arrive swapped.
func (r *Reader) sequential(off int64) bool {
	return r.lastEnd > 0 && off >= r.lastEnd-Chunk && off <= r.lastEnd+Chunk
}

// ReadAt reads into dest at off. It returns io.EOF at the end, as
// io.ReaderAt does. A random read or a failed chunk drops the window.
func (r *Reader) ReadAt(ctx context.Context, dest []byte, off int64) (int, error) {
	r.mu.Lock()
	if !r.covers(off) {
		if !r.sequential(off) {
			r.reset()
			r.lastEnd = off + int64(len(dest))
			r.mu.Unlock()
			return r.read(dest, off)
		}
		r.reset()
		r.next = off
	}
	r.window = min(max(r.window*2, Chunk), WindowMax)
	for !r.eof && r.next < off+int64(len(dest))+r.window {
		r.parts = append(r.parts, r.fetch(r.next))
		r.next += Chunk
	}
	// Keep one chunk behind the reader for a swapped request.
	for len(r.parts) > 1 && r.parts[1].off+Chunk <= off {
		r.parts = r.parts[1:]
	}
	var parts []*part
	for _, p := range r.parts {
		if p.off < off+int64(len(dest)) && p.off+Chunk > off {
			parts = append(parts, p)
		}
	}
	r.lastEnd = max(r.lastEnd, off+int64(len(dest)))
	r.mu.Unlock()

	n := 0
	for _, p := range parts {
		select {
		case <-p.done:
		case <-ctx.Done():
			return n, ctx.Err()
		}
		if p.err != nil {
			r.Drop()
			return n, p.err
		}
		from := off + int64(n) - p.off
		if from >= int64(p.n) {
			r.eofSet()
			return n, io.EOF
		}
		n += copy(dest[n:], p.buf[from:p.n])
		if p.n < Chunk {
			r.eofSet()
			if n < len(dest) {
				return n, io.EOF
			}
		}
	}
	return n, nil
}

// fetch starts reading the chunk at off. r.mu is held.
func (r *Reader) fetch(off int64) *part {
	p := &part{off: off, buf: make([]byte, Chunk), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		var err error
		p.n, err = r.read(p.buf, off)
		if !errors.Is(err, io.EOF) {
			p.err = err
		}
	}()
	return p
}

// eofSet stops requesting chunks past the end of the file.
func (r *Reader) eofSet() {
	r.mu.Lock()
	r.eof = true
	r.mu.Unlock()
}

// Drop forgets the chunks read ahead. Call it after a write, so the next
// read sees the written bytes.
func (r *Reader) Drop() {
	r.mu.Lock()
	r.reset()
	r.lastEnd = 0
	r.mu.Unlock()
}
