package cx

import (
	"context"
	"io"

	"github.com/skycoin/skycoin-cx/t0-cx-core-terminal"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// ProgramRunOptions are what the host gives a run of ProgramRun. A nil field
// takes what the cx command takes.
type ProgramRunOptions struct {
	// ProgramRunOptionsStdoutWriter and ProgramRunOptionsStderrWriter take
	// the output of the run, os.Stdout and os.Stderr when nil.
	ProgramRunOptionsStdoutWriter io.Writer
	ProgramRunOptionsStderrWriter io.Writer
	// ProgramRunOptionsStdinReader is the input of read() and of the terminal
	// library. Nil reads as the end of input.
	ProgramRunOptionsStdinReader io.Reader
	// ProgramRunOptionsScreen is the screen of the terminal library. Nil
	// writes to standard output and has no keys, no size and no raw mode.
	ProgramRunOptionsScreen terminal.Screen
	// ProgramRunOptionsOsprocCommandRun answers osproc.Run in place of a
	// started process. Nil starts a process, as cx does.
	ProgramRunOptionsOsprocCommandRun ast.OsprocCommandRunFunction
	// ProgramRunOptionsStopContext stops the run when it is done, even a run
	// that makes no host calls. The old loop stops before its next step and
	// vm at its next backward jump. The run prints no error and ProgramRun
	// returns valuetypes.CXRuntimeStopped. Nil never stops the run.
	ProgramRunOptionsStopContext context.Context
	// ProgramRunOptionsFileSystem is the backing of the file library in
	// place of the one --file-system and --sandbox open. The host keeps it
	// and closes it after the run. A backing given to several programs is
	// called from their goroutines at once. Nil opens the backing as cx does.
	ProgramRunOptionsFileSystem sandbox.FileSystem

	// ProgramRunOptionsStateReader reads what the run does while it runs. The
	// host makes one for each run. Nil reads nothing.
	ProgramRunOptionsStateReader *ProgramRunStateReader

	// programRunStateRelease ends the part of the run that holds
	// programRunStateLock. ProgramRun sets it.
	programRunStateRelease func()
}
