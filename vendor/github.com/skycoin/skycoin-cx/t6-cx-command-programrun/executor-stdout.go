package programrun

import (
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. ExecutorRun runs vm, whose collector
	// it gives the roots of the old loop, or the old loop, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// executorStdout writes to the standard output of the program that runs,
// its ProgramStdoutWriter or the os.Stdout of the moment, which a test may
// replace.
type executorStdout struct {
	executorStdoutProgram *ast.CXProgram
}

// Write writes text to the standard output of the program. A failed write
// is ignored, as fmt.Println in the old loop ignores it.
func (stdout *executorStdout) Write(text []byte) (int, error) {
	return stdout.executorStdoutProgram.ProgramStdoutWriterOf().Write(text)
}
