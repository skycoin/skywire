//go:build linux && !android

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/readahead_linux.go c4-vis-cli
// Read ahead for sequential reads of a FUSE mounted sftp file.
package cliptyfs

import (
	"context"
	"errors"
	"io"

	"github.com/pkg/sftp"
)

// The kernel keeps at most 128 KiB of FUSE readahead in flight (bdi
// read_ahead_kb), so a sequential read waits one round trip per 256 KiB.
// The handle reads further ahead itself, growing the window up to
// readAheadMax while the reads stay sequential.
const (
	readAheadChunk = 256 << 10
	readAheadMax   = 8 << 20
)

// readAheadPart is one chunk read from the peer in the background.
type readAheadPart struct {
	off  int64
	buf  []byte
	n    int
	err  error
	done chan struct{}
}

// readAhead holds the chunks requested ahead of a sequential reader.
// parts are contiguous and ascending. Guarded by sftpHandle.raMu.
type readAhead struct {
	parts   []*readAheadPart
	next    int64 // offset after the last requested chunk
	window  int64 // bytes to keep requested past the reader
	lastEnd int64 // offset after the previous read, to spot sequential reads
	eof     bool
}

func (ra *readAhead) reset() {
	ra.parts, ra.next, ra.window, ra.eof = nil, 0, 0, false
}

// covers reports whether off lies in the requested chunks.
func (ra *readAhead) covers(off int64) bool {
	return len(ra.parts) > 0 && off >= ra.parts[0].off && off < ra.next
}

// sequential reports whether a read at off continues the previous reads. The
// kernel sends two readahead requests at once, so they may arrive swapped.
func (ra *readAhead) sequential(off int64) bool {
	return ra.lastEnd > 0 && off >= ra.lastEnd-readAheadChunk && off <= ra.lastEnd+readAheadChunk
}

// readAheadRead serves a read at off from chunks fetched ahead when the reads
// are sequential, and reads directly otherwise.
func (h *sftpHandle) readAheadRead(ctx context.Context, dest []byte, off int64) (int, error) {
	h.raMu.Lock()
	ra := &h.ra
	if !ra.covers(off) {
		if !ra.sequential(off) {
			ra.reset()
			ra.lastEnd = off + int64(len(dest))
			h.raMu.Unlock()
			return h.readDirect(dest, off)
		}
		ra.reset()
		ra.next = off
	}
	ra.window = min(max(ra.window*2, readAheadChunk), readAheadMax)
	for !ra.eof && ra.next < off+int64(len(dest))+ra.window {
		ra.parts = append(ra.parts, h.readAheadFetch(ra.next))
		ra.next += readAheadChunk
	}
	// Keep one chunk behind the reader for a swapped request.
	for len(ra.parts) > 1 && ra.parts[1].off+readAheadChunk <= off {
		ra.parts = ra.parts[1:]
	}
	var parts []*readAheadPart
	for _, p := range ra.parts {
		if p.off < off+int64(len(dest)) && p.off+readAheadChunk > off {
			parts = append(parts, p)
		}
	}
	ra.lastEnd = max(ra.lastEnd, off+int64(len(dest)))
	h.raMu.Unlock()

	n := 0
	for _, p := range parts {
		select {
		case <-p.done:
		case <-ctx.Done():
			return n, ctx.Err()
		}
		if p.err != nil {
			h.readAheadDrop()
			return n, p.err
		}
		from := off + int64(n) - p.off
		if from >= int64(p.n) {
			h.readAheadEOF()
			return n, io.EOF
		}
		n += copy(dest[n:], p.buf[from:p.n])
		if p.n < readAheadChunk {
			h.readAheadEOF()
			if n < len(dest) {
				return n, io.EOF
			}
		}
	}
	return n, nil
}

// readAheadFetch starts reading the chunk at off. Called with raMu held.
func (h *sftpHandle) readAheadFetch(off int64) *readAheadPart {
	p := &readAheadPart{off: off, buf: make([]byte, readAheadChunk), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		var err error
		p.n, err = h.readDirect(p.buf, off)
		if !errors.Is(err, io.EOF) {
			p.err = err
		}
	}()
	return p
}

// readAheadEOF stops requesting chunks past the end of the file.
func (h *sftpHandle) readAheadEOF() {
	h.raMu.Lock()
	h.ra.eof = true
	h.raMu.Unlock()
}

// readAheadDrop forgets the chunks read ahead, after a write or an error.
func (h *sftpHandle) readAheadDrop() {
	h.raMu.Lock()
	h.ra.reset()
	h.ra.lastEnd = 0
	h.raMu.Unlock()
}

// readDirect reads at off. io.EOF stays out of with, which takes it for a
// lost session.
func (h *sftpHandle) readDirect(dest []byte, off int64) (int, error) {
	var n int
	var eof bool
	err := h.with(func(f *sftp.File) error {
		var err error
		n, err = f.ReadAt(dest, off)
		if errors.Is(err, io.EOF) {
			eof, err = true, nil
		}
		return err
	})
	if err == nil && eof {
		err = io.EOF
	}
	return n, err
}
