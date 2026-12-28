//go:build linux && !android

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/readahead_linux.go c4-vis-cli
// Read ahead for sequential reads of a FUSE mounted sftp file.
package cliptyfs

import (
	"errors"
	"io"

	"github.com/0magnet/sftp"

	"github.com/skycoin/skywire/pkg/readahead"
)

// The kernel keeps at most 128 KiB of FUSE readahead in flight (bdi
// read_ahead_kb), so each handle reads further ahead with a readahead.Reader.
const readAheadMax = readahead.WindowMax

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
