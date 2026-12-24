// Package cmdutil pkg/cmdutil/terminal.go c1-com-util
package cmdutil

import (
	"io"
	"os"
)

// Terminal reports whether the calling command's standard output is a
// terminal that takes color, and its width in columns, 0 when not known. A
// command run in-process is asked about its own output, a shell's tab or pipe,
// not the process's, which may be a log or another terminal entirely.
func Terminal() (color bool, cols int) { return terminalOf(Stdout()) }

// terminalOf is Terminal for w. NO_COLOR and TERM=dumb take the color away
// and leave the width.
func terminalOf(w io.Writer) (color bool, cols int) {
	tty, cols := terminal(w)
	if !tty {
		return false, 0
	}
	return os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb", cols
}

// StderrTerminal says whether the calling command's standard error (Stderr) is
// a terminal, and how wide it is, 0 when it does not say.
func StderrTerminal() (terminalFound bool, cols int) { return terminal(Stderr()) }
