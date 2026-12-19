//go:build js

package glterm

import (
	"errors"
	"os"
)

// errNoPty is Start's and StartFunc's error in a browser, which has no ptys
// and no programs to start on one.
var errNoPty = errors.New("glterm: there are no ptys here; run the program in this process with StartStream")

// signalHangup is the hangup Close sends a program in this process, as js
// has no SIGHUP of its own.
type signalHangup struct{}

func (signalHangup) String() string { return "hangup" }
func (signalHangup) Signal()        {}

// hangupSignal is what Close sends a session's program.
var hangupSignal os.Signal = signalHangup{}

// Start has no pty to run a shell on here.
func Start(string, []string, int, int) (*Session, error) { return nil, errNoPty }

// StartFunc has no pty to give fn here.
func StartFunc(func(*os.File, <-chan os.Signal) int, int, int) (*Session, error) {
	return nil, errNoPty
}

// ptyFile is nil: every session here is a TabStream's.
func (*Session) ptyFile() *os.File { return nil }

// ptySizeSet has no pty to size.
func ptySizeSet(*os.File, int, int, int, int) {}

// foregroundGroup has no pty to ask.
func foregroundGroup(*os.File) int { return -1 }
