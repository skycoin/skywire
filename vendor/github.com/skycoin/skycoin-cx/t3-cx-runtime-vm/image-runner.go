package vm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-terminal"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// ImageRunner runs an image of sys/cxir in a fresh machine and gives back
// its exit code (decision D153). The image passes ir.ImageCheck, the loader
// check of an image file, and may only use the library operations the
// running program enables, ImageRunnerOperations. The machine it runs on
// has no runner, so an image it runs cannot run another.
type ImageRunner struct {
	ImageRunnerStore      *ir.ImageStore
	ImageRunnerOperations opcodetable.OpcodeSet
	imageRunnerMachine    Machine
	imageRunnerMemory     []byte
	imageRunnerLabels     []uint64
	imageRunnerGid        int64
	imageRunnerActive     bool
	imageRunnerStarted    bool
	imageRunnerMain       bool
}

// ImageRunnerNew returns a runner of the images of store for a program that
// enables operations, with its machine and output buffer made.
func ImageRunnerNew(store *ir.ImageStore, operations *opcodetable.OpcodeSet) *ImageRunner {
	runner := &ImageRunner{ImageRunnerStore: store, ImageRunnerOperations: *operations}
	runner.imageRunnerMemory = make([]byte, ImageRunMemoryMax+ir.ImageCheckTailSizeBytes)
	runner.imageRunnerLabels = make([]uint64, store.ImageStoreRoom.ImageStoreRoomInstructions/64+1)
	runner.imageRunnerMachine.MachineOutput = make([]byte, 0, MachineOutputMin)
	runner.imageRunnerMachine.MachineHeapFreeRatioMinimum = opcodetable.HeapFreeRatioMinimumDefault
	runner.imageRunnerMachine.MachineHeapFreeRatioMaximum = opcodetable.HeapFreeRatioMaximumDefault
	runner.imageRunnerMachine.MachineStopRequested = &runner.imageRunnerMachine.machineStopRequestedNever
	runner.imageRunnerMachine.machineRunStateParent = true
	return runner
}

// imageRunnerStart checks the image of imageGid and loads it into the
// machine, false when it is refused and must not run.
func (runner *ImageRunner) imageRunnerStart(current *ir.Image, imageGid int64) bool {
	image := runner.ImageRunnerStore.ImageStoreRunBegin(current, imageGid)
	if image == nil {
		return false
	}
	memorySizeBytes := uint64(ir.ImageScratchStart(image)) + uint64(image.ImageScratchSizeBytes)
	if !ir.ImageOperationsWithin(image, &runner.ImageRunnerOperations) || ir.ImageCompilerEnabled(image) || ir.ImageCheckLabelWords(image) > len(runner.imageRunnerLabels) ||
		ir.ImageCheck(image, runner.imageRunnerLabels) != ir.ImageCheckProblemNone || memorySizeBytes > ImageRunMemoryMax {
		runner.ImageRunnerStore.ImageStoreRunEnd(imageGid)
		return false
	}
	machine := &runner.imageRunnerMachine
	machine.MachineImage = image
	machine.machineDataEnd = ir.ImageDataEnd(image)
	machine.machineHeapEnd = machine.machineDataEnd + image.ImageHeapSizeBytes
	machine.MachineHeapSizeBytes = 0
	machine.MachineMemory = runner.imageRunnerMemory[:memorySizeBytes+ir.ImageCheckTailSizeBytes]
	clear(machine.MachineMemory)
	machine.MachineImageStore = runner.ImageRunnerStore
	machine.MachineImageRunner = nil
	machine.MachineCompiler = nil
	output := machine.MachineOutput
	machine.Reset()
	machine.MachineOutput = output
	runner.imageRunnerGid = imageGid
	runner.imageRunnerActive = true
	runner.imageRunnerStarted = false
	runner.imageRunnerMain = image.ImageEntryInit == ir.ImageFuncNone
	return true
}

// imageRunnerResume runs the loaded image until it ends or stops with a
// full output or a flush, which the caller serves before it resumes. It
// returns the stop, whether the image ended, and its exit code when it did.
// A failed test counts and goes on, and an error ends the image with the
// exit code of its stop, printing nothing.
func (runner *ImageRunner) imageRunnerResume() (Stop, bool, int32) {
	machine := &runner.imageRunnerMachine
	image := machine.MachineImage
	var stop Stop
	switch {
	case runner.imageRunnerStarted:
		stop = machine.Resume()
	case runner.imageRunnerMain:
		stop = machine.Run(image.ImageEntryMain, runner.imageRunnerMainFramePointer())
	default:
		stop = machine.Run(image.ImageEntryInit, 0)
	}
	runner.imageRunnerStarted = true
	for {
		switch {
		case stop == StopOutputFull || stop == StopOutputFlush:
			return stop, false, 0
		case stop == StopTestFailed:
			stop = machine.Resume()
			continue
		case stop == StopReturn && !runner.imageRunnerMain:
			runner.imageRunnerMain = true
			stop = machine.Run(image.ImageEntryMain, runner.imageRunnerMainFramePointer())
			continue
		}
		code := StopExitCodes[stop]
		if stop == StopReturn && machine.MachineTestFailures > 0 {
			code = valuetypes.CXAssert
		}
		runner.imageRunnerActive = false
		runner.ImageRunnerStore.ImageStoreRunEnd(runner.imageRunnerGid)
		return stop, true, code
	}
}

// imageRunnerMainFramePointer is where the frame of main starts, after the
// frame of *init when the image has one.
func (runner *ImageRunner) imageRunnerMainFramePointer() uint32 {
	image := runner.imageRunnerMachine.MachineImage
	if image.ImageEntryInit == ir.ImageFuncNone {
		return 0
	}
	return image.ImageFuncs[image.ImageEntryInit].FuncFrameSizeBytes
}

// ImageRunnerRun runs the image of imageGid to its end for a caller that is
// not a machine, the old loop, passing its output to write at every stop.
// It returns the exit code, -1 when the image is refused. current is the
// image of the caller, nil when it has none, and terminalState, netState,
// files and runState are its libraries, which the image shares.
// VIOLATION HOST-092: H, gives an image a terminal state of the host. It moves to cx-host.
func (runner *ImageRunner) ImageRunnerRun(current *ir.Image, imageGid int64, terminalState *terminal.ProgramState, netState *MachineNetState, files *MachineFileState, runState *runstate.CxRunState, clockHostAbi *hostabi.ProgramState, write func([]byte)) int32 {
	if runner.imageRunnerActive || !runner.imageRunnerStart(current, imageGid) {
		return -1
	}
	machine := &runner.imageRunnerMachine
	machine.MachineTerminal, machine.MachineNet, machine.MachineRunState, machine.MachineClockHostAbi = terminalState, netState, runState, clockHostAbi
	machine.machineFilesSet(files)
	for {
		_, done, code := runner.imageRunnerResume()
		write(machine.MachineOutput)
		machine.MachineOutput = machine.MachineOutput[:0]
		if done {
			return code
		}
	}
}
