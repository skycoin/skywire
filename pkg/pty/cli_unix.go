//go:build !windows && !(js && wasm)

// Package pty pkg/pty/cli_unix.go c3-vis-pty
package pty

import (
	"os"

	"golang.org/x/term"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// fileControl runs fn on f's descriptor. Unlike f.Fd it leaves a tab's terminal
// non-blocking, which its shell needs to end a read.
func fileControl(f *os.File, fn func(fd int)) error {
	conn, err := f.SyscallConn()
	if err != nil {
		fn(int(f.Fd()))
		return nil
	}
	return conn.Control(func(fd uintptr) { fn(int(fd)) })
}

// terminalSize is the size of the first of streams that is a terminal, or nil.
func terminalSize(streams ...any) (size *WinSize) {
	for _, s := range streams {
		f, ok := s.(*os.File)
		if !ok {
			continue
		}
		_ = fileControl(f, func(fd int) { //nolint:errcheck // a closed file has no size
			cols, rows, err := term.GetSize(fd)
			if err == nil && cols > 0 && rows > 0 {
				size = terminalSizeOf(uint16(cols), uint16(rows)) //nolint:gosec // the kernel holds them as uint16
			}
		})
		if size != nil {
			return size
		}
	}
	return nil
}

// prepareStdin sets stdin to raw mode and provides a function to restore the original state.
// An in-process run whose input is no terminal has none to set: its host
// already hands each key over unchanged.
func (cli *CLI) prepareStdin() (restore func(), err error) {
	stdin, ok := cmdutil.Stdin().(*os.File)
	if !ok {
		return func() {}, nil
	}
	var oldState *term.State
	if cerr := fileControl(stdin, func(fd int) {
		if term.IsTerminal(fd) {
			oldState, err = term.MakeRaw(fd)
		}
	}); cerr != nil {
		err = cerr
	}
	if err != nil {
		cli.Log.
			WithError(err).
			Warn("Failed to set stdin to raw mode.")
		return nil, err
	}
	if oldState == nil {
		return func() {}, nil
	}
	return func() {
		// Attempt to restore state.
		var rerr error
		if cerr := fileControl(stdin, func(fd int) { rerr = term.Restore(fd, oldState) }); cerr != nil {
			rerr = cerr
		}
		if rerr != nil {
			cli.Log.
				WithError(rerr).
				Error("Failed to restore original stdin state.")
		}
	}, nil
}
