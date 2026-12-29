package programrun

import (
	"fmt"
	"io"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. Only the state of a
	// run that ended is released here, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// RunInvariantFailurePrint writes the check that ended a run to stderr and
// returns the exit code of the run.
func RunInvariantFailurePrint(stderr io.Writer, failure *assert.RunInvariantFailure) int32 {
	fmt.Fprintf(stderr, "%s\n\n%s", failure.Error(), failure.RunInvariantFailureStack) //nolint:errcheck // the run has ended
	return assert.ExitCode
}

// RunInvariantFailureEnd ends the run of prgrm after a failed check. It
// releases the sockets, files and library objects of the run, which touches no
// other run, and returns the exit code.
func RunInvariantFailureEnd(prgrm *ast.CXProgram, failure *assert.RunInvariantFailure) int32 {
	executorNetRunStop(prgrm)
	prgrm.ProgramFilesClose()
	prgrm.CxRunState.CxRunStateRelease()
	prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeEndedFault)
	return RunInvariantFailurePrint(prgrm.ProgramStderrWriterOf(), failure)
}
