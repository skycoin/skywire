//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package glterm

import (
	"os"
	"strings"
	"syscall"

	"github.com/0magnet/xterm-go/vt"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// StartFunc runs fn in this process on a pty of cols by rows, for a program
// with no binary to start, as in a phone's app. fn gets the pty's terminal
// and the Ctrl+C (os.Interrupt) and Ctrl+\ (SIGQUIT) typed into it, which the
// kernel delivers to no one for a terminal the process did not start on.
// The session is done when fn has returned.
func StartFunc(fn func(tty *os.File, sig <-chan os.Signal) int, cols, rows int) (*Session, error) {
	o := vt.NewOptions()
	o.Scrollback = 5000
	o.XTVersion = "progterm-gl"
	s := &Session{Term: vt.NewTerminal(o), done: make(chan struct{})}
	s.Term.Resize(cols, rows)

	ptm, pts, err := pty.Open()
	if err != nil {
		return nil, err
	}
	if ptm, err = pollable(ptm); err != nil {
		pts.Close() //nolint:errcheck,gosec // failed already
		return nil, err
	}
	ptySizeSet(ptm, cols, rows, 0, 0)
	sig := make(chan os.Signal, 4)
	s.pty, s.hangup, s.programEnded = ptm, sig, make(chan struct{})
	s.commandMarksWatch()
	s.Term.OnData = func(d string) {
		signalFor(ptm, d, sig)
		s.pty.WriteString(d) //nolint:errcheck,gosec // a closed pty ends the session on the read side
	}
	// The program can find its tab by its terminal, for a TabSurface.
	dev, registered := terminalDevice(pts)
	if registered {
		sessionsByTerminal.Store(dev, s)
	}
	go func() {
		fn(pts, sig)
		close(s.programEnded)
		pts.Close() //nolint:errcheck,gosec // with the program's own copies closed, the pty's reads end
	}()
	go func() {
		<-s.done
		if registered {
			sessionsByTerminal.CompareAndDelete(dev, s)
		}
	}()
	go s.read()
	return s, nil
}

// pollable is f made non-blocking and given to Go's poller, so that Close
// ends a Read waiting on it. creack/pty leaves a pty's master blocking, and
// a Read blocked in the kernel keeps it open through Close. Nothing may call
// Fd on the result, which would make it blocking again.
func pollable(f *os.File) (*os.File, error) {
	fd, err := unix.Dup(int(f.Fd()))
	f.Close() //nolint:errcheck,gosec // the copy is kept
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd) //nolint:errcheck,gosec // failed already
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
}

// ptyControl runs f on ptm's descriptor without making it blocking.
func ptyControl(ptm *os.File, f func(fd int)) {
	if c, err := ptm.SyscallConn(); err == nil {
		c.Control(func(fd uintptr) { f(int(fd)) }) //nolint:errcheck,gosec // f sees nothing on failure
	}
}

// ptySizeSet sets ptm's terminal size: cols by rows cells, w by h pixels.
func ptySizeSet(ptm *os.File, cols, rows, w, h int) {
	ws := &unix.Winsize{Col: uint16(cols), Row: uint16(rows), Xpixel: uint16(w), Ypixel: uint16(h)} //nolint:gosec // a window's size
	ptyControl(ptm, func(fd int) {
		unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, ws) //nolint:errcheck,gosec // a closed pty keeps no size
	})
}

// foregroundGroup is the process group in front on ptm's terminal (tcgetpgrp),
// or -1 when it cannot be read.
func foregroundGroup(ptm *os.File) int {
	group := -1
	ptyControl(ptm, func(fd int) {
		if g, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP); err == nil {
			group = g
		}
	})
	return group
}

// signalFor sends the signal a typed interrupt or quit character raises, when
// the terminal's settings say the kernel would raise one: ISIG on, as while a
// command runs, and not at a prompt or in a full-screen program.
func signalFor(ptm *os.File, typed string, sig chan<- os.Signal) {
	var t *unix.Termios
	ptyControl(ptm, func(fd int) {
		if v, err := unix.IoctlGetTermios(fd, ioctlGetTermios); err == nil {
			t = v
		}
	})
	if t == nil || t.Lflag&unix.ISIG == 0 {
		return
	}
	send := func(s os.Signal) {
		select {
		case sig <- s:
		default: // one waiting is as good as several
		}
	}
	if c := t.Cc[unix.VINTR]; c != 0 && strings.IndexByte(typed, c) >= 0 {
		send(os.Interrupt)
	}
	if c := t.Cc[unix.VQUIT]; c != 0 && strings.IndexByte(typed, c) >= 0 {
		send(syscall.SIGQUIT)
	}
}
