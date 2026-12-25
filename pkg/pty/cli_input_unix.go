//go:build unix && !tinygo

// Package pty pkg/pty/cli_input_unix.go c3-vis-pty
package pty

import (
	"context"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// inputPollMS is how often inputCopy looks whether its session has ended.
const inputPollMS = 100

// inputStops says inputCopy ends with its context.
const inputStops = true

// inputCopy copies the terminal's keys to w until ctx ends. It reads only when a
// key is waiting, so an ended session never takes one meant for the next command.
func inputCopy(ctx context.Context, w io.Writer, r io.Reader) {
	f, ok := r.(*os.File)
	if !ok {
		_, _ = io.Copy(w, r) //nolint:errcheck
		return
	}
	buf := make([]byte, 32*1024)
	for ctx.Err() == nil {
		if !inputWaiting(f) {
			continue
		}
		n, err := f.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// inputWaiting waits up to inputPollMS for f to have input, an end or an error.
// Where f cannot be polled it says yes, and the read waits instead.
func inputWaiting(f *os.File) bool {
	waiting := true
	err := fileControl(f, func(fd int) {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}} //nolint:gosec // a descriptor fits
		n, err := unix.Poll(fds, inputPollMS)
		waiting = n > 0 || (err != nil && !errors.Is(err, unix.EINTR))
	})
	return err != nil || waiting
}
