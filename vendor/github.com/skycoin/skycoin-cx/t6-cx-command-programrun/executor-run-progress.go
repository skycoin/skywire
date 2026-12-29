package programrun

import (
	"fmt"

	"github.com/skycoin/skycoin-cx/t0-cx-core-output"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This runs vm or the old
	// loop, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	vm "github.com/skycoin/skycoin-cx/t3-cx-runtime-vm"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-interpreter"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
)

// ExecutorRunProgress is a run of a plan that returns to its caller while the
// program waits for a time, so one goroutine or a browser timer can serve many
// runs. A caller that drops one first ends it with ProgramStopRequest and
// ExecutorRunProgressContinue.
type ExecutorRunProgress struct {
	executorRunProgressProgram   *ast.CXProgram
	executorRunProgressArguments []string
	// executorRunProgressMachine is nil on the old loop.
	executorRunProgressMachine      *vm.Machine
	executorRunProgressWriter       *output.Writer
	executorRunProgressLibrariesEnd func()
	executorRunProgressMainStarted  bool
	executorRunProgressStarted      bool
	executorRunProgressEnded        bool
	executorRunProgressExitCode     int32
}

// ExecutorRunProgressStart prepares the run of plan, which executes nothing
// before the first ExecutorRunProgressContinue.
func ExecutorRunProgressStart(prgrm *ast.CXProgram, plan *ExecutorRunPlan, cxArgs []string) *ExecutorRunProgress {
	progress := &ExecutorRunProgress{executorRunProgressProgram: prgrm, executorRunProgressArguments: cxArgs}
	switch {
	case plan.ExecutorRunPlanEnded:
		progress.executorRunProgressEnd(plan.ExecutorRunPlanExitCode)
	case plan.ExecutorRunPlanVm:
		progress.executorRunProgressMachine = executorVmMachineMake(prgrm, &plan.ExecutorRunPlanImage, cxArgs)
		progress.executorRunProgressVmPrepare()
	}
	return progress
}

// ExecutorRunProgressContinue runs the program until it ends or waits for a
// time. It returns the exit code and true at the end. After false the caller
// waits for ExecutorRunProgressWaitNanosecondsRead and calls it again. It waits
// itself for what is left.
func (progress *ExecutorRunProgress) ExecutorRunProgressContinue() (exitCode int32, ended bool) {
	switch {
	case progress.executorRunProgressEnded:
	case progress.executorRunProgressMachine != nil:
		if code, vmEnded := progress.executorRunProgressVmContinue(); vmEnded {
			progress.executorRunProgressEnd(code)
		}
	default:
		progress.executorRunProgressOldLoopContinue()
	}
	return progress.executorRunProgressExitCode, progress.executorRunProgressEnded
}

// ExecutorRunProgressWaitNanosecondsRead returns how long the program still
// waits, 0 when it can go on.
func (progress *ExecutorRunProgress) ExecutorRunProgressWaitNanosecondsRead() int64 {
	prgrm := progress.executorRunProgressProgram
	if progress.executorRunProgressEnded || prgrm.ProgramHostAbi == nil {
		return 0
	}
	return prgrm.ProgramHostAbi.ProgramStateWaitNanosecondsRead()
}

// executorRunProgressEnd keeps the exit code and closes what the run opened.
func (progress *ExecutorRunProgress) executorRunProgressEnd(exitCode int32) {
	progress.executorRunProgressEnded, progress.executorRunProgressExitCode = true, exitCode
	if progress.executorRunProgressLibrariesEnd != nil {
		progress.executorRunProgressLibrariesEnd()
	}
	progress.executorRunProgressProgram.ProgramFilesClose()
	executorNetRunStop(progress.executorRunProgressProgram)
}

func (progress *ExecutorRunProgress) executorRunProgressOldLoopContinue() {
	prgrm := progress.executorRunProgressProgram
	prgrm.ProgramTimeWaitReturns = true
	err := interpreter.RunCompiled(prgrm, 0, progress.executorRunProgressArguments)
	prgrm.ProgramTimeWaitReturns = false
	switch {
	case err != nil:
		fmt.Fprintln(prgrm.ProgramStderrWriterOf(), "error:", err) //nolint:errcheck // the run has ended
		progress.executorRunProgressEnd(valuetypes.CXInternalError)
	case prgrm.ProgramExitCalled:
		progress.executorRunProgressEnd(prgrm.ProgramExitCode)
	case prgrm.ProgramStopped:
		progress.executorRunProgressEnd(valuetypes.CXRuntimeStopped)
	case prgrm.RuntimeError.RuntimeErrorRecordRaised:
		progress.executorRunProgressEnd(int32(printer.RuntimeErrorPrint(prgrm)))
	case prgrm.ProgramTimeWaiting:
	case prgrm.ProgramAssertFailed:
		progress.executorRunProgressEnd(valuetypes.CXAssert)
	default:
		progress.executorRunProgressEnd(valuetypes.CXSuccess)
	}
}
