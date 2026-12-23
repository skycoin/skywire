package core

import (
	"fmt"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. ExecutorRun runs vm, whose collector
	// it gives the roots of the old loop, or the old loop, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-interpreter"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
)

// ExecutorRunPlan is a program ExecutorRunPlanBuild made ready to run, and
// ExecutorRunPlanRun runs it. ExecutorRunPlanEnded is a program that ended
// before it ran, with ExecutorRunPlanExitCode. ExecutorRunPlanVm runs
// ExecutorRunPlanImage on vm, and otherwise the program runs on the old
// loop.
type ExecutorRunPlan struct {
	ExecutorRunPlanImage    ir.Image
	ExecutorRunPlanVm       bool
	ExecutorRunPlanEnded    bool
	ExecutorRunPlanExitCode int32
}

// ExecutorRunPlanBuild does the part of ExecutorRun before the run: it
// resolves the libraries, lowers prgrm and gives the libraries their tables.
// It writes the state the libraries share in the process, so a host that
// runs several programs at once builds one plan at a time.
func ExecutorRunPlanBuild(prgrm *ast.CXProgram, executor ast.CompileTargetExecutorName) ExecutorRunPlan {
	LibrariesEnabledResolve(prgrm)
	if code := OperationRefused(prgrm); code != 0 {
		fmt.Fprintln(prgrm.ProgramStdoutWriterOf(), OperationRefusalLine(prgrm, code))
		return ExecutorRunPlan{ExecutorRunPlanEnded: true, ExecutorRunPlanExitCode: valuetypes.CXRuntimeLibraryDisabled}
	}
	if LibrariesActive(prgrm)[opcodetable.LibraryCodeNet] {
		if err := executorNetRunStart(prgrm); err != nil {
			fmt.Fprintf(prgrm.ProgramStderrWriterOf(), "library %s: %s\n", opcodetable.LibraryNameOf(opcodetable.LibraryCodeNet), err)
			return ExecutorRunPlan{ExecutorRunPlanEnded: true, ExecutorRunPlanExitCode: valuetypes.CXInternalError}
		}
	}
	prgrm.CxIrState.CxIrStateMngGrowBoundary()
	prgrm.CxIrState.StringPool.StringPoolFreeze()
	if LibrariesActive(prgrm)[opcodetable.LibraryCodeCompiler] {
		// vm passes its type table and image store to every call (D152).
		compileropcodes.LibraryPrepare(&prgrm.ProgramOperationsEnabled, prgrm.ProgramOutputMode, nil, nil)
	}

	if executor != ExecutorOld {
		image, _, outside := ExecutorLowerWithOldLoopOperators(prgrm)
		switch {
		case outside == "":
			// An operator OpcodeOldLoopOperatorRun runs, and a callback it
			// makes, take the operand buffers of the old loop.
			prgrm.RunBuffersPrepare()
			return ExecutorRunPlan{ExecutorRunPlanImage: image, ExecutorRunPlanVm: true}
		case executor == ExecutorVm:
			fmt.Fprintf(prgrm.ProgramStderrWriterOf(), "cannot run on vm: %s\n", outside)
			return ExecutorRunPlan{ExecutorRunPlanEnded: true, ExecutorRunPlanExitCode: valuetypes.CXRuntimeNotImplemented}
		}
	}

	LibrariesPrepare(prgrm)
	interpreter.RunPrepare(prgrm)
	return ExecutorRunPlan{}
}

// ExecutorRunPlanRun runs prgrm as plan says and returns the exit code, see
// ExecutorRun. A run that ExecutorRunPlanBuild prepared reads no state of the
// process apart from the system libraries the program calls, and closes the
// sockets and files of prgrm at its end.
func ExecutorRunPlanRun(prgrm *ast.CXProgram, plan *ExecutorRunPlan, cxArgs []string) int32 {
	defer executorNetRunStop(prgrm)
	defer prgrm.ProgramFilesClose()
	switch {
	case plan.ExecutorRunPlanEnded:
		return plan.ExecutorRunPlanExitCode
	case plan.ExecutorRunPlanVm:
		return ExecutorVmRun(prgrm, &plan.ExecutorRunPlanImage, cxArgs)
	}
	if err := interpreter.RunCompiled(prgrm, 0, cxArgs); err != nil {
		fmt.Fprintln(prgrm.ProgramStderrWriterOf(), "error:", err)
		return valuetypes.CXInternalError
	}
	if prgrm.ProgramExitCalled {
		return prgrm.ProgramExitCode
	}
	if prgrm.ProgramStopped {
		return valuetypes.CXRuntimeStopped
	}
	if prgrm.RuntimeError.RuntimeErrorRecordRaised {
		return int32(printer.RuntimeErrorPrint(prgrm))
	}
	if prgrm.ProgramAssertFailed {
		return valuetypes.CXAssert
	}
	return valuetypes.CXSuccess
}
