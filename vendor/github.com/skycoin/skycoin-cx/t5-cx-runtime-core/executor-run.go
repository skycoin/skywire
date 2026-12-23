package core

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-output"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. ExecutorRun runs vm, whose collector
	// it gives the roots of the old loop, or the old loop, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	vm "github.com/skycoin/skycoin-cx/t3-cx-runtime-vm"
	lower "github.com/skycoin/skycoin-cx/t4-cx-compiler-lower"
	"github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-cxiropcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-metaopcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-reflectopcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-serializeopcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
)

// The --executor values. auto runs a program on vm when every function
// lowers and on the old loop otherwise, step 5 of #408.
const (
	ExecutorAuto ast.CompileTargetExecutorName = "auto"
	ExecutorOld  ast.CompileTargetExecutorName = "old"
	ExecutorVm   ast.CompileTargetExecutorName = "vm"
)

// ExecutorOutputSizeBytes is the output buffer of a vm run.
const ExecutorOutputSizeBytes = 64 << 10

// ExecutorLower lowers prgrm. It returns "" when the program can run on vm:
// every function lowered, there is a main function, and the frames of *init
// and main fit the stack, which the old loop checks only for main. Otherwise
// it returns why not.
func ExecutorLower(prgrm *ast.CXProgram) (image ir.Image, failures []lower.Failure, outside ExecutorVmRefusalText) {
	image, failures = lower.Program(prgrm)
	return executorLowerCheck(prgrm, image, failures)
}

// ExecutorLowerWithOldLoopOperators is ExecutorLower for a run of prgrm in
// this process, with lower.ProgramWithOldLoopOperators. The image may run
// operators of prgrm on the old loop, so only ExecutorVmRunMachine with prgrm
// runs it.
func ExecutorLowerWithOldLoopOperators(prgrm *ast.CXProgram) (image ir.Image, failures []lower.Failure, outside ExecutorVmRefusalText) {
	image, failures = lower.ProgramWithOldLoopOperators(prgrm)
	return executorLowerCheck(prgrm, image, failures)
}

// executorLowerCheck is the check of ExecutorLower on a lowered image.
func executorLowerCheck(prgrm *ast.CXProgram, image ir.Image, failures []lower.Failure) (ir.Image, []lower.Failure, ExecutorVmRefusalText) {
	switch {
	case len(failures) > 0:
		return image, failures, executorFailureDescribe(prgrm, failures[0])
	case image.ImageEntryMain == ir.ImageFuncNone:
		return image, failures, "no main function"
	}
	entries := uint64(image.ImageFuncs[image.ImageEntryMain].FuncFrameSizeBytes)
	if image.ImageEntryInit != ir.ImageFuncNone {
		entries += uint64(image.ImageFuncs[image.ImageEntryInit].FuncFrameSizeBytes)
	}
	if entries > uint64(image.ImageStackSizeBytes) {
		return image, failures, "the frames of *init and main do not fit the stack"
	}
	return image, failures, ""
}

// executorFailureDescribe names the reason and function of a failure.
func executorFailureDescribe(prgrm *ast.CXProgram, failure lower.Failure) ExecutorVmRefusalText {
	description := ExecutorVmRefusalText(lower.ReasonNames[failure.FailureReason])
	if failure.FailureReason == lower.ReasonOperationRefused {
		return description + ", " + ExecutorVmRefusalText(opcodetable.LibraryOperationName(int(failure.FailureOpcode)))
	}
	if failure.FailureReason == lower.ReasonOpcodeOutsideSubset {
		if function := ast.ExtensionFunctionOf(int(failure.FailureOpcode)); function != nil {
			description += " " + ExecutorVmRefusalText(function.ExtensionFunctionName)
		}
		if row, found := opcodetable.OpcodeLifecycleLiveByCode(int(failure.FailureOpcode)); found {
			description += " " + ExecutorVmRefusalText(row.BuiltinName)
		}
	}
	return description + " in " + ExecutorVmRefusalText(prgrm.CXProgramNameText(prgrm.CxIrState.CXFunctionMng.CXFunctionGet(prgrm.CXProgramFunctionSlotGid(failure.FailureFunction)).NameGid))
}

// ExecutorVmRun runs image on vm as execute.RunCompiled and runProgram run
// prgrm, writing to its standard output. It returns the exit code: CXSuccess,
// CXAssert after a failed test, or the code of a runtime error, which it
// prints like printer.RuntimeErrorPrint.
// cxArgs become os.Args before main, as on the old loop.
func ExecutorVmRun(prgrm *ast.CXProgram, image *ir.Image, cxArgs []string) int32 {
	machine := vm.MachineNew(image, ExecutorOutputSizeBytes)
	if image.ImageHeapSizeBytes != 0 {
		// os.Args lives on the heap, so only an image with one reads it.
		machine.MachineArgumentsAddress = lower.OsArgsAddress(prgrm)
		for _, argument := range cxArgs {
			machine.MachineArguments = append(machine.MachineArguments, []byte(argument))
		}
	}
	if ir.ImageCompilerEnabled(image) {
		machine.MachineCompiler = compileropcodes.VmOpcodeRun
	}
	return ExecutorVmRunMachine(prgrm, machine)
}

// ExecutorVmRunMachine runs the image of machine from a reset machine, see
// ExecutorVmRun.
func ExecutorVmRunMachine(prgrm *ast.CXProgram, machine *vm.Machine) int32 {
	image := machine.MachineImage
	machine.Reset()
	machine.MachineHostProvider = prgrm.ProgramHostProviderOf()
	machine.MachineStopRequested = &prgrm.ProgramStopRequested
	machine.MachineTerminal = &prgrm.ProgramTerminal
	machine.MachineNet = prgrm.ProgramNet
	machine.MachineFiles = &prgrm.ProgramFiles
	machine.MachineHeapFreeRatioMinimum = prgrm.ProgramHeapFreeRatioMinimumOf()
	machine.MachineHeapFreeRatioMaximum = prgrm.ProgramHeapFreeRatioMaximumOf()
	if machine.MachineExtensionCall == nil {
		machine.MachineExtensionCall = prgrm.ProgramExtensionVmCall
	}
	if machine.MachineProgramRun == nil {
		machine.MachineProgramRun = vm.ProgramRunner(prgrm.ProgramOsprocRun)
	}
	if machine.MachineOldLoopOperatorRun == nil && image.ImageHeapSizeBytes != 0 {
		machine.MachineOldLoopOperatorRun = executorOldLoopOperatorRunner(prgrm)
	}
	if image.ImageHeapSizeBytes != 0 && (len(image.ImageTypeTable) != 0 || machine.MachineImageStore != nil) {
		defer executorOldLoopLibrariesShare(prgrm, machine)()
	}
	if image.ImageHeapSizeBytes != 0 && machine.MachineHeapCollector == nil {
		heapStart := ir.ImageDataEnd(image)
		ast.GarbageCollectorRootsPrepare(prgrm, valuetypes.Pointer(image.ImageHeapSizeBytes), valuetypes.Pointer(heapStart+image.ImageHeapSizeBytes))
		machine.MachineHeapCollector = executorHeapCollector(prgrm)
	}
	writer := executorWriter(prgrm, image.ImageOutputMode)
	framePointer := uint32(0)
	if image.ImageEntryInit != ir.ImageFuncNone {
		if code, ended := executorVmRunEntry(prgrm, machine, writer, image.ImageEntryInit, 0); ended || code != valuetypes.CXSuccess {
			return code
		}
		framePointer = image.ImageFuncs[image.ImageEntryInit].FuncFrameSizeBytes
	}
	if stop := machine.ArgumentsWrite(); stop != vm.StopReturn {
		printer.VmErrorPrint(prgrm, machine, stop)
		return vm.StopExitCodes[stop]
	}
	if code, ended := executorVmRunEntry(prgrm, machine, writer, image.ImageEntryMain, framePointer); ended || code != valuetypes.CXSuccess {
		return code
	}
	if machine.MachineTestFailures > 0 {
		return valuetypes.CXAssert
	}
	return valuetypes.CXSuccess
}

// executorHeapCollector collects the heap of a vm run of prgrm with the roots
// the old loop would use: the globals and the frames of the machine.
func executorHeapCollector(prgrm *ast.CXProgram) vm.HeapCollector {
	var machine *vm.Machine
	frameAt := func(i int) (uint32, uint32) {
		if uint32(i) < machine.MachineDepth {
			frame := &machine.MachineFrames[i]
			return frame.FrameFunction, frame.FramePointer
		}
		return machine.MachineFunction, machine.MachineFramePointer
	}
	return func(running *vm.Machine) valuetypes.Pointer {
		machine = running
		image := running.MachineImage
		heapStart := ir.ImageDataEnd(image)
		memory := running.MachineMemory[:heapStart+image.ImageHeapSizeBytes]
		return ast.GarbageCollectorVmCollect(prgrm, memory, valuetypes.Pointer(heapStart), running.MachineHeapPointer, int(running.MachineDepth)+1, frameAt)
	}
}

// executorVmRunEntry runs one entry function, serving the resumable stops.
// A full output is handed to writer, and every other stop waits until the
// output is written, so an error or a failed test prints after it. ended is
// an os.Exit, which ends the run with its code.
func executorVmRunEntry(prgrm *ast.CXProgram, machine *vm.Machine, writer *output.Writer, entry uint32, framePointer uint32) (code int32, ended bool) {
	stop := machine.Run(entry, framePointer)
	for {
		if stop == vm.StopOutputFull {
			writer.WriterHandOff(machine.MachineOutput)
		} else {
			writer.WriterFlush(machine.MachineOutput)
		}
		machine.MachineOutput = machine.MachineOutput[:0]
		switch {
		case stop == vm.StopReturn:
			return valuetypes.CXSuccess, false
		case stop == vm.StopProgramExit:
			return machine.MachineExitCode, true
		case stop == vm.StopProgramStopped:
			return valuetypes.CXRuntimeStopped, true
		case stop == vm.StopTestFailed:
			printer.VmTestFailureWrite(prgrm.ProgramStdoutWriterOf(), machine)
		case stop == vm.StopOldLoopOperatorFault:
			printer.VmErrorPrint(prgrm, machine, stop)
			return int32(prgrm.RuntimeError.RuntimeErrorRecordCode), false
		case !vm.Resumable(stop):
			printer.VmErrorPrint(prgrm, machine, stop)
			return vm.StopExitCodes[stop], false
		}
		stop = machine.Resume()
	}
}

// executorWriter returns the writer of mode for a run of prgrm, made at the
// first run of prgrm in mode, so a run allocates nothing (decision D142).
func executorWriter(prgrm *ast.CXProgram, mode output.Mode) *output.Writer {
	if prgrm.ProgramVmOutputWriters[mode] == nil {
		prgrm.ProgramVmOutputWriters[mode] = output.WriterNew(&executorStdout{executorStdoutProgram: prgrm}, mode)
	}
	return prgrm.ProgramVmOutputWriters[mode]
}

// ExecutorMemoryLimitsClamp keeps the heap and stack sizes below
// constants.EscapeOffsetFlag, after the flags of cx have set them. It
// writes only a size it changes, so a run on another goroutine that reads
// them races with nothing when no flag set them.
func ExecutorMemoryLimitsClamp() {
	if clampedSizeBytes := min(opcodetable.HeapSizeMaxBytes, opcodetable.EscapeOffsetFlag/2); clampedSizeBytes != opcodetable.HeapSizeMaxBytes {
		opcodetable.HeapSizeMaxBytes = clampedSizeBytes
	}
	if clampedSizeBytes := min(opcodetable.HeapSizeInit, opcodetable.HeapSizeMaxBytes); clampedSizeBytes != opcodetable.HeapSizeInit {
		opcodetable.HeapSizeInit = clampedSizeBytes
	}
	if clampedSizeBytes := min(opcodetable.StackSizeBytes, opcodetable.EscapeOffsetFlag/4); clampedSizeBytes != opcodetable.StackSizeBytes {
		opcodetable.StackSizeBytes = clampedSizeBytes
	}
}

// ExecutorRun runs the compiled or deserialized prgrm with executor, one of
// ExecutorAuto, ExecutorOld and ExecutorVm, and cxArgs as os.Args. It
// returns the exit code, after printing any runtime error.
func ExecutorRun(prgrm *ast.CXProgram, executor ast.CompileTargetExecutorName, cxArgs []string) int32 {
	plan := ExecutorRunPlanBuild(prgrm, executor)
	return ExecutorRunPlanRun(prgrm, &plan, cxArgs)
}

// ExecutorImageBuild keeps the enabled libraries prgrm calls and lowers it
// to the image cx build --target=image writes, which the compiler library
// builds too (decision D152). When the program has no image it returns why
// and the exit code of cx build.
func ExecutorImageBuild(prgrm *ast.CXProgram) (image ir.Image, problem ExecutorImageRefusalText, code int32) {
	LibrariesEnabledResolve(prgrm)
	for library, enabled := range prgrm.ProgramLibrariesEnabled {
		prgrm.ProgramLibrariesEnabled[library] = enabled && prgrm.ProgramLibrariesUsed[library]
		if !prgrm.ProgramLibrariesUsed[library] {
			prgrm.ProgramOperationsEnabled.OpcodeSetLibraryRemove(library)
		}
	}
	prgrm.CxIrState.CxIrStateMngGrowBoundary()
	prgrm.CxIrState.StringPool.StringPoolFreeze()
	if refused := OperationRefused(prgrm); refused != 0 {
		return image, ExecutorImageRefusalText(OperationRefusalLine(prgrm, refused)), valuetypes.CXRuntimeLibraryDisabled
	}
	image, _, outside := ExecutorLower(prgrm)
	if outside != "" {
		return image, "cannot run on vm: " + ExecutorImageRefusalText(outside), valuetypes.CXRuntimeNotImplemented
	}
	if image.ImageHeapSizeBytes != 0 {
		return image, ExecutorImageHeapRefusal, valuetypes.CXRuntimeNotImplemented
	}
	return image, "", valuetypes.CXSuccess
}

// LibrariesPrepare gives the reflect, serialize, meta, cxir and compiler
// libraries the tables of prgrm, which the old loop reads. A host that runs
// prgrm on the old loop without ExecutorRun calls it before the run.
func LibrariesPrepare(prgrm *ast.CXProgram) {
	compilerActive := LibrariesActive(prgrm)[opcodetable.LibraryCodeCompiler]
	reflectopcodes.LibraryPrepare(prgrm)
	serializeopcodes.LibraryPrepare(reflectopcodes.Library.LibraryTypeTable)
	metaopcodes.LibraryPrepare(reflectopcodes.Library.LibraryTypeTable)
	if LibrariesActive(prgrm)[opcodetable.LibraryCodeCxir] || compilerActive {
		// The old loop reads the image vm would run, lowered once here (D153).
		var current *ir.Image
		if image, _, outside := ExecutorLower(prgrm); outside == "" {
			current = &image
		}
		cxiropcodes.LibraryPrepare(current, &prgrm.ProgramOperationsEnabled)
	}
	if compilerActive {
		compileropcodes.LibraryPrepare(&prgrm.ProgramOperationsEnabled, prgrm.ProgramOutputMode, reflectopcodes.Library.LibraryTypeTable.ReflectTableBytes, cxiropcodes.Library.LibraryImageStore)
	}
}
