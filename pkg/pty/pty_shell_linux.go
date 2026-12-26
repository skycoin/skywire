//go:build linux

// Package pty pkg/pty/pty_shell_linux.go c3-vis-pty
package pty

import (
	"errors"
	"os"
	"strings"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// ShellInProcess, where set, is the shell a session started with DefaultCmd
// runs in this process on the pty's terminal, as in the Android app, which has
// no skywire binary to exec. sig carries the Ctrl+C and Ctrl+\ typed into it.
var ShellInProcess func(tty *os.File, sig <-chan os.Signal, env []string) int

// shellInProcessStart starts ShellInProcess on a new pty when it is set and
// the session asks for the default shell, and reports whether it did.
func (s *Pty) shellInProcessStart(name string, args []string, size *WinSize, env []string) (bool, error) {
	shell := ShellInProcess
	if shell == nil || name != DefaultCmd || len(args) != 0 || s.runAs != nil {
		return false, nil
	}
	ptm, pts, err := pty.Open()
	if err != nil {
		return true, err
	}
	if size != nil {
		if err := pty.Setsize(ptm, size.PtySize()); err != nil {
			_ = ptm.Close() //nolint:errcheck
			_ = pts.Close() //nolint:errcheck
			return true, err
		}
	}
	if err := flushOnSignalDisable(pts); err != nil {
		_ = ptm.Close() //nolint:errcheck
		_ = pts.Close() //nolint:errcheck
		return true, err
	}
	sig := make(chan os.Signal, 4)
	go func() {
		shell(pts, sig, env)
		_ = pts.Close() //nolint:errcheck // with the shell's copies closed, reads of ptm end
	}()
	s.pty, s.shellSignals = ptm, sig
	return true, nil
}

// flushOnSignalDisable keeps the terminal from dropping pending output on
// Ctrl+C. The shell may already have answered the key by then.
func flushOnSignalDisable(tty *os.File) error {
	conn, err := tty.SyscallConn()
	if err != nil {
		return err
	}
	var termiosErr error
	err = conn.Control(func(fd uintptr) {
		var t *unix.Termios
		if t, termiosErr = unix.IoctlGetTermios(int(fd), unix.TCGETS); termiosErr != nil { //nolint:gosec // a file descriptor fits
			return
		}
		t.Lflag |= unix.NOFLSH
		termiosErr = unix.IoctlSetTermios(int(fd), unix.TCSETS, t) //nolint:gosec // a file descriptor fits
	})
	return errors.Join(err, termiosErr)
}

// shellSignalSend sends the signal a typed interrupt or quit character raises
// when the terminal has ISIG on, as the kernel would for a process it started.
func shellSignalSend(ptm *os.File, typed []byte, sig chan os.Signal) {
	t, err := unix.IoctlGetTermios(int(ptm.Fd()), unix.TCGETS)
	if err != nil || t.Lflag&unix.ISIG == 0 {
		return
	}
	if c := t.Cc[unix.VINTR]; c != 0 && strings.IndexByte(string(typed), c) >= 0 {
		shellSignalOffer(sig, os.Interrupt)
	}
	if c := t.Cc[unix.VQUIT]; c != 0 && strings.IndexByte(string(typed), c) >= 0 {
		shellSignalOffer(sig, syscall.SIGQUIT)
	}
}
