//go:build unix && !ios && !tinygo && !(android && !cgo)

// Package commands cmd/skywire/commands/sh_window_stdio.go c4-vis-cli
package commands

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"github.com/skycoin/skywire/pkg/logging"
)

// stdioCaptureQueue is how many reads of output wait for a slow tab before
// more is dropped, so the pipe is always drained and no writer blocks.
const stdioCaptureQueue = 512

// stdioCaptureStopWait is how long stop waits for queued output to reach the
// process's own stderr.
const stdioCaptureStopWait = 2 * time.Second

// stdioCapture moves the process's fd 1 and 2 onto pipes it reads, and shows
// what arrives there in the oldest open tab: output no in-process run claims,
// such as yamux's to os.Stderr or a library's through the standard logger.
type stdioCapture struct {
	stdoutFD, stderrFD int      // the process's own, dup'd
	stderr             *os.File // on stderrFD, where output goes with no tab
	stderrPrevious     *os.File // os.Stderr before the capture
	stderrPipe         *os.File // os.Stderr during the capture
	queue              chan []byte
	dropped            atomic.Int64
	done               chan struct{}

	mu   sync.Mutex
	tabs []*os.File // open tabs' terminals, the first tab first
}

// stdioCaptureStart moves fd 1 and 2 onto pipes the returned capture reads.
//
// The pipe on fd 2 does not block its writers. A crash freezes the reader
// while the runtime writes the traceback to fd 2 and then to the crash output,
// so a full blocking pipe would hang the dying process. os.Stderr becomes a
// pollable file on that pipe, so Go code still waits rather than drops.
func stdioCaptureStart() (*stdioCapture, error) {
	c := &stdioCapture{stdoutFD: -1, stderrFD: -1, queue: make(chan []byte, stdioCaptureQueue), done: make(chan struct{})}
	var outPipe, errPipe [2]int
	opened := []int{}
	fail := func(err error) (*stdioCapture, error) {
		_ = unix.Dup2(c.stdoutFD, 1) //nolint:errcheck // a no-op unless fd 1 was moved
		_ = unix.Dup2(c.stderrFD, 2) //nolint:errcheck
		for _, fd := range opened {
			_ = unix.Close(fd) //nolint:errcheck
		}
		return nil, err
	}
	var err error
	if c.stdoutFD, err = unix.Dup(1); err != nil {
		return nil, err
	}
	opened = append(opened, c.stdoutFD)
	if c.stderrFD, err = unix.Dup(2); err != nil {
		return fail(err)
	}
	opened = append(opened, c.stderrFD)
	if err = unix.Pipe(outPipe[:]); err != nil {
		return fail(err)
	}
	opened = append(opened, outPipe[:]...)
	if err = unix.Pipe(errPipe[:]); err != nil {
		return fail(err)
	}
	opened = append(opened, errPipe[:]...)
	for _, fd := range opened {
		unix.CloseOnExec(fd)
	}
	if err = unix.SetNonblock(errPipe[1], true); err != nil {
		return fail(err)
	}
	if err = unix.Dup2(outPipe[1], 1); err != nil {
		return fail(err)
	}
	if err = unix.Dup2(errPipe[1], 2); err != nil {
		return fail(err)
	}
	_ = unix.Close(outPipe[1]) //nolint:errcheck // fd 1 holds the write end
	c.stderr = os.NewFile(uintptr(c.stderrFD), "/dev/stderr")
	c.stderrPrevious = os.Stderr
	c.stderrPipe = os.NewFile(uintptr(errPipe[1]), "/dev/stderr")
	// What arrives on the pipes is shown in a tab, so loggers color it.
	logging.TerminalFileAdd(c.stderrPipe)
	logging.TerminalFileAdd(os.Stdout)
	os.Stderr = c.stderrPipe
	if err := logging.CrashOutputStderr(c.stderr); err != nil {
		fmt.Fprintln(c.stderr, "skywire sh: crash output:", err) //nolint:errcheck
	}
	var readers sync.WaitGroup
	for _, fd := range []int{outPipe[0], errPipe[0]} {
		readers.Go(func() { c.read(os.NewFile(uintptr(fd), "stdio capture")) })
	}
	go func() {
		readers.Wait()
		close(c.queue)
	}()
	go c.write()
	return c, nil
}

// read drains a pipe until every write end is closed, never waiting on a tab.
func (c *stdioCapture) read(r *os.File) {
	defer r.Close() //nolint:errcheck
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			select {
			case c.queue <- bytes.Clone(buf[:n]):
			default:
				c.dropped.Add(int64(n))
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *stdioCapture) write() {
	defer close(c.done)
	for b := range c.queue {
		if n := c.dropped.Swap(0); n > 0 {
			b = append(fmt.Appendf(nil, "skywire sh: %d bytes of output dropped, the tab was too slow\n", n), b...)
		}
		c.writeTab(b)
	}
}

// writeTab writes b to the first open tab, or to the process's own stderr
// when none is left.
func (c *stdioCapture) writeTab(b []byte) {
	for {
		c.mu.Lock()
		var tab *os.File
		if len(c.tabs) > 0 {
			tab = c.tabs[0]
		}
		c.mu.Unlock()
		if tab == nil {
			_, _ = c.stderr.Write(b) //nolint:errcheck // nowhere left to report it
			return
		}
		// The tab's line editor may have turned off the newline translation.
		if _, err := tab.Write(bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))); err == nil {
			return
		}
		c.tabRemove(tab)
	}
}

// tabAdd makes tty a tab output can go to, in front of the others if first.
func (c *stdioCapture) tabAdd(tty *os.File, first bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if first {
		c.tabs = slices.Insert(c.tabs, 0, tty)
	} else {
		c.tabs = append(c.tabs, tty)
	}
}

func (c *stdioCapture) tabRemove(tty *os.File) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tabs = slices.DeleteFunc(c.tabs, func(t *os.File) bool { return t == tty })
}

// stop puts the process's own fd 1 and 2 back, and waits a moment for queued
// output to reach its stderr.
func (c *stdioCapture) stop() {
	c.mu.Lock()
	c.tabs = nil
	c.mu.Unlock()
	_ = unix.Dup2(c.stdoutFD, 1)       //nolint:errcheck // nothing better to do with fd 1
	_ = unix.Dup2(c.stderrFD, 2)       //nolint:errcheck
	_ = logging.CrashOutputStderr(nil) //nolint:errcheck // the runtime's fd 2 copy is back
	logging.TerminalFileRemove(c.stderrPipe)
	logging.TerminalFileRemove(os.Stdout)
	if os.Stderr == c.stderrPipe {
		os.Stderr = c.stderrPrevious
		_ = c.stderrPipe.Close() //nolint:errcheck // a logger still holding it now fails, not blocks
	}
	select {
	case <-c.done:
	case <-time.After(stdioCaptureStopWait):
		// A child process still holds the pipe; the writer keeps forwarding.
	}
}
