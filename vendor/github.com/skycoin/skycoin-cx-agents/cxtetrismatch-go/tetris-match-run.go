// Package cxtetrismatch runs the two player CX Tetris of t0-tetrismatch-cx on
// the cx linked into the calling Go program, as the skywire visor does.
package cxtetrismatch

import (
	"context"
	"io"
	"os"

	cx "github.com/skycoin/skycoin-cx/t11-cx-command-cx"

	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	terminal "github.com/skycoin/skycoin-cx/t0-cx-library-terminal"
)

// RunOptions is what the host gives a match.
type RunOptions struct {
	// RunOptionsStdoutWriter takes a line when a match starts, loses its
	// connection or ends. RunOptionsStderrWriter takes the errors of cx.
	RunOptionsStdoutWriter io.Writer
	RunOptionsStderrWriter io.Writer
	// RunOptionsScreen is the terminal the match draws on and reads its keys
	// from.
	RunOptionsScreen terminal.Screen
	// RunOptionsStopContext ends the match when it is done.
	RunOptionsStopContext context.Context
	// RunOptionsSourceRoot is the folder the CX sources are written below
	// for the run, os.TempDir when empty.
	RunOptionsSourceRoot string
}

// Run plays with arguments, the ++name=value arguments of
// t0-tetrismatch-cx, until the player leaves or the stop context is done. It
// returns the exit code, 0 for a stop. The host registers the library of
// github.com/skycoin/cx-tcell before the first run. Several matches run at
// once in one process.
func Run(arguments []string, options RunOptions) (int, error) {
	folder, err := os.MkdirTemp(options.RunOptionsSourceRoot, "cx-tetris-match-")
	if err != nil {
		return valuetypes.CXInternalError, err
	}
	defer func() { _ = os.RemoveAll(folder) }()
	if err := matchSourceWrite(folder); err != nil {
		return valuetypes.CXInternalError, err
	}
	code := cx.ProgramRun(append([]string{"--enable=net,tcell,clock", "--output-mode=instant", folder}, arguments...), cx.ProgramRunOptions{
		ProgramRunOptionsStdoutWriter: options.RunOptionsStdoutWriter,
		ProgramRunOptionsStderrWriter: options.RunOptionsStderrWriter,
		ProgramRunOptionsScreen:       options.RunOptionsScreen,
		ProgramRunOptionsStopContext:  options.RunOptionsStopContext,
	})
	if code == valuetypes.CXRuntimeStopped {
		code = valuetypes.CXSuccess
	}
	return code, nil
}
