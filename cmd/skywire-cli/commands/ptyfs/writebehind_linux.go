//go:build linux && !android

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/writebehind_linux.go c4-vis-cli
// Write behind for sequential writes to a FUSE mounted sftp file.
package cliptyfs

import (
	"strings"

	"github.com/pkg/sftp"
)

// writeDirect writes all of b at off, reopening the file on a new session if needed.
func (h *sftpHandle) writeDirect(b []byte, off int64) (int, error) {
	var n int
	err := h.with(func(f *sftp.File) error {
		var err error
		n, err = f.WriteAt(b, off)
		return err
	})
	return n, err
}

// handleOpened adds h to the handles whose writes writesDrain waits for.
func (r *sftpRoot) handleOpened(h *sftpHandle) {
	r.handlesMu.Lock()
	defer r.handlesMu.Unlock()
	if r.handles == nil {
		r.handles = make(map[*sftpHandle]struct{})
	}
	r.handles[h] = struct{}{}
}

func (r *sftpRoot) handleReleased(h *sftpHandle) {
	r.handlesMu.Lock()
	defer r.handlesMu.Unlock()
	delete(r.handles, h)
}

// writesDrain waits for the writes in flight on every handle open on the
// remote path p, so the peer's size and contents include them. A failed
// write stays with its handle, which returns it from Flush or Release.
func (r *sftpRoot) writesDrain(p string) {
	r.handlesMu.Lock()
	var open []*sftpHandle
	for h := range r.handles {
		if h.path == p {
			open = append(open, h)
		}
	}
	r.handlesMu.Unlock()
	for _, h := range open {
		_ = h.wb.Flush() //nolint:errcheck // returned by the handle's own Flush
	}
}

// handlePath is the remote path h is reopened at.
func (r *sftpRoot) handlePath(h *sftpHandle) string {
	r.handlesMu.Lock()
	defer r.handlesMu.Unlock()
	return h.path
}

// handlesRenamed moves the open handles on from, and on what is below it, to to.
func (r *sftpRoot) handlesRenamed(from, to string) {
	r.handlesMu.Lock()
	defer r.handlesMu.Unlock()
	for h := range r.handles {
		if h.path == from || strings.HasPrefix(h.path, from+"/") {
			h.path = to + h.path[len(from):]
		}
	}
}
