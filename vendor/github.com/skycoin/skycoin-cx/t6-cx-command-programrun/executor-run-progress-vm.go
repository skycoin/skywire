package programrun

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. The machine gets the
	// collector of the program, see docs/GarbageCollector.md "The vm".
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	vm "github.com/skycoin/skycoin-cx/t3-cx-runtime-vm"
)

// executorRunProgressVmPrepare gives the machine the state and the host of its program.
func (progress *ExecutorRunProgress) executorRunProgressVmPrepare() {
	prgrm, machine := progress.executorRunProgressProgram, progress.executorRunProgressMachine
	image := machine.MachineImage
	machine.Reset()
	machine.MachineHostProvider = prgrm.ProgramHostProviderOf()
	machine.MachineStopRequested = &prgrm.ProgramStopRequested
	machine.MachineTerminal = &prgrm.ProgramTerminal
	machine.MachineNet = prgrm.ProgramNet
	machine.MachineRunState = &prgrm.CxRunState
	machine.MachineHostAbi, machine.MachineClockHostAbi = prgrm.ProgramHostAbi, prgrm.ProgramHostAbi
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
		progress.executorRunProgressLibrariesEnd = executorOldLoopLibrariesShare(prgrm, machine)
	}
	if image.ImageHeapSizeBytes != 0 && machine.MachineHeapCollector == nil {
		heapStart := ir.ImageDataEnd(image)
		ast.GarbageCollectorRootsPrepare(prgrm, valuetypes.Pointer(image.ImageHeapSizeBytes), valuetypes.Pointer(heapStart+image.ImageHeapSizeBytes))
		machine.MachineHeapCollector = executorHeapCollector(prgrm)
	}
	progress.executorRunProgressWriter = executorWriter(prgrm, image.ImageOutputMode)
}

// executorRunProgressVmContinue runs *init and main, or goes on with the one
// that waited.
func (progress *ExecutorRunProgress) executorRunProgressVmContinue() (exitCode int32, ended bool) {
	machine := progress.executorRunProgressMachine
	var stop vm.Stop
	switch initEntry := machine.MachineImage.ImageEntryInit; {
	case progress.executorRunProgressStarted:
		stop = machine.Resume()
	case initEntry != ir.ImageFuncNone:
		stop = machine.Run(initEntry, 0)
	default:
		stop = progress.executorRunProgressVmMainRun()
	}
	progress.executorRunProgressStarted = true
	for {
		if code, stopEnded := executorVmStopServe(progress.executorRunProgressProgram, machine, progress.executorRunProgressWriter, stop); stopEnded || code != valuetypes.CXSuccess {
			return code, true
		}
		switch {
		case stop == vm.StopTimeWait:
			return valuetypes.CXSuccess, false
		case stop != vm.StopReturn:
			stop = machine.Resume()
		case !progress.executorRunProgressMainStarted:
			stop = progress.executorRunProgressVmMainRun()
		case machine.MachineTestFailures > 0:
			return valuetypes.CXAssert, true
		default:
			return valuetypes.CXSuccess, true
		}
	}
}

// executorRunProgressVmMainRun gives the program os.Args and starts main, with
// its frame after the frame of *init.
func (progress *ExecutorRunProgress) executorRunProgressVmMainRun() vm.Stop {
	machine := progress.executorRunProgressMachine
	image := machine.MachineImage
	progress.executorRunProgressMainStarted = true
	if stop := machine.ArgumentsWrite(); stop != vm.StopReturn {
		progress.executorRunProgressProgram.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeEndedFault)
		return stop
	}
	framePointer := uint32(0)
	if image.ImageEntryInit != ir.ImageFuncNone {
		framePointer = image.ImageFuncs[image.ImageEntryInit].FuncFrameSizeBytes
	}
	return machine.Run(image.ImageEntryMain, framePointer)
}
