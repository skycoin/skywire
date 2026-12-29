package vm

import (
	"sync/atomic"

	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-core-hostcommand"
	"github.com/skycoin/skycoin-cx/t0-cx-core-terminal"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// Machine runs one image. MachineFrames[:MachineDepth] are the callers of
// MachineFunction. After a stop, MachineFunction, MachinePc,
// MachineFramePointer and MachineStackPointer say where it stopped.
type Machine struct {
	MachineImage        *ir.Image
	MachineMemory       []byte
	MachineOutput       []byte
	MachineTestFailures uint32
	MachineDepth        uint32
	MachineFunction     uint32
	MachinePc           uint32
	MachineFramePointer uint32
	MachineStackPointer uint32
	machineResumePc     uint32
	machineDataEnd      uint32
	machineHeapEnd      uint32
	machinePrintCursor  uint32
	// machineFormatSizeBytes counts the bytes sprintf formatted so far, see
	// formatAppend.
	machineFormatSizeBytes uint32
	// machinePrintPlanScratch holds one value a print plan formats.
	machinePrintPlanScratch [printPlanValueMax]byte
	MachineFrames           [ir.ImageCallDepthMax]Frame
	// MachineImageStore holds the images of sys/cxir and sys/compiler and
	// MachineImageRunner runs them, nil for an image that enables neither.
	MachineImageStore  *ir.ImageStore
	MachineImageRunner *ImageRunner
	// MachineCompiler runs the opcodes of sys/compiler, nil where the Go
	// compiler is not linked and for an image CxProgramImageRun runs.
	MachineCompiler CompilerOpcodeRunner
	// MachineHostProvider runs the file commands of the slow path, set by
	// the host as CXProgram.ProgramHostProvider is, docs/Sandbox.md.
	// VIOLATION HOST-099: H, the machine holds the old command layer beside the ABI. It moves to cx-host.
	MachineHostProvider hostcommand.Provider
	// MachineFiles holds the open files and the file log of the program, which
	// an image it runs shares. The host sets it.
	MachineFiles *MachineFileState
	// VIOLATION HOST-100: H, the machine holds a command of the old layer. It moves to cx-host.
	machineCommand hostcommand.Command
	// VIOLATION HOST-101: H, the machine holds a result of the old layer. It moves to cx-host.
	machineCommandResult hostcommand.CommandResult
	// The heap, see machine-heap-allocate.go. Its fields are those of HeapSegmentStruct
	// of the old loop. MachineHeapRequest is the size of the allocation
	// that stopped with StopHeapExhausted.
	MachineHeapPointer       valuetypes.Pointer
	MachineHeapSizeBytes     valuetypes.Pointer
	MachineHeapPressure      valuetypes.Pointer
	MachineHeapPressureLimit valuetypes.Pointer
	MachineHeapRequest       uint64
	MachineHeapCollector     HeapCollector
	// MachineHeapFreeRatioMinimum and MachineHeapFreeRatioMaximum keep the
	// free part of the heap between them after a collection, as the old loop
	// does with the ratios of its program.
	MachineHeapFreeRatioMinimum float32
	MachineHeapFreeRatioMaximum float32
	// MachineStopRequested stops the run with StopProgramStopped at the next
	// backward jump once another goroutine sets it. It is never nil.
	// VIOLATION HOST-102: H, another goroutine stops the run at a step that differs by run, needs that step in the record.
	MachineStopRequested      *atomic.Bool
	machineStopRequestedNever atomic.Bool
	// MachineTerminal is the terminal library of the program, never nil, and
	// MachineNet its net library, nil for a program without it. The host sets
	// them.
	// VIOLATION HOST-103: H, the machine holds the terminal of the host. It moves to cx-host.
	MachineTerminal *terminal.ProgramState
	MachineNet      *MachineNetState
	// MachineRunState is the run state the machine shares with its program,
	// never nil. The host sets it.
	MachineRunState *runstate.CxRunState
	// machineRunStateParent is true for an image that another machine runs, whose
	// stops are no state of the run.
	machineRunStateParent bool
	// machineEntry is the function that Run started.
	machineEntry uint32
	// machineTimeWaiting is true from StopTimeWait to the next Resume.
	machineTimeWaiting bool
	// MachineHostAbi is the host ABI of the program, nil for a program without
	// it. The host sets it.
	MachineHostAbi *hostabi.ProgramState
	// MachineClockHostAbi is the host ABI that the clock opcodes read. An image
	// of sys/cxir has it too and no MachineHostAbi. The host sets it.
	MachineClockHostAbi *hostabi.ProgramState
	// MachineExitCode is the code of the os.Exit that stopped the run with
	// StopProgramExit.
	MachineExitCode int32
	// MachineArguments are the program arguments os.Args gets before main, at
	// MachineArgumentsAddress, 0 for a program without os.Args. See
	// ArgumentsWrite.
	MachineArguments        [][]byte
	MachineArgumentsAddress uint32
	// MachineProgramRun runs osproc.Run for OpcodeOsprocRun, set by the host,
	// nil where the osproc library is not linked.
	// VIOLATION HOST-104: H, the machine holds a function that starts a process. It moves to cx-host.
	MachineProgramRun ProgramRunner
	// MachineExtensionCall runs the vm form of a registered function for
	// OpcodeExtensionCall, set by the host, nil where none is registered.
	MachineExtensionCall ExtensionCallRunner
	// MachineOldLoopOperatorRun runs OpcodeOldLoopOperatorRun, set by the host
	// that compiled the program, nil for a machine without one.
	MachineOldLoopOperatorRun OldLoopOperatorRunner
	// machinePath holds the cleaned path of a file opcode.
	machinePath []byte
	// machineWriteSizeHeaderBytes holds the length os.WriteStr writes before
	// the bytes, as 8 little endian bytes.
	machineWriteSizeHeaderBytes [8]byte
}

// MachineNew sizes the memory of a machine for image and gives it an output
// buffer of outputSizeBytes bytes, at least MachineOutputMin.
// VIOLATION HOST-105: H, makes a terminal state of the host for every machine. It moves to cx-host.
func MachineNew(image *ir.Image, outputSizeBytes int) *Machine {
	machine := &Machine{MachineImage: image}
	machine.machineDataEnd = ir.ImageDataEnd(image)
	machine.MachineHostProvider = machineHostProviderDefault()
	machine.machineFilesSet(&MachineFileState{})
	machine.MachineHeapFreeRatioMinimum = opcodetable.HeapFreeRatioMinimumDefault
	machine.MachineHeapFreeRatioMaximum = opcodetable.HeapFreeRatioMaximumDefault
	machine.MachineStopRequested = &machine.machineStopRequestedNever
	machine.MachineTerminal = &terminal.ProgramState{}
	machine.MachineRunState = &runstate.CxRunState{}
	machine.machineHeapEnd = machine.machineDataEnd + image.ImageHeapSizeBytes
	machine.MachineMemory = make([]byte, int(ir.ImageScratchStart(image))+int(image.ImageScratchSizeBytes)+ir.ImageCheckTailSizeBytes)
	machine.MachineOutput = make([]byte, 0, max(outputSizeBytes, MachineOutputMin))
	if ir.ImageCxirEnabled(image) || ir.ImageCompilerEnabled(image) {
		machine.MachineImageStore = ir.ImageStoreNew(ir.ImageStoreRoomDefault)
		machine.MachineImageStore.ImageStoreCurrentSet(image)
		machine.MachineImageRunner = ImageRunnerNew(machine.MachineImageStore, &image.ImageOperationsEnabled)
	}
	machine.Reset()
	return machine
}

// Reset clears the stack, the output, the test count and the heap and reloads
// the data segment and the type table.
func (machine *Machine) Reset() {
	image := machine.MachineImage
	clear(machine.MachineMemory[:image.ImageDataStart])
	copy(machine.MachineMemory[image.ImageDataStart:machine.machineDataEnd], image.ImageData)
	copy(machine.MachineMemory[ir.ImageTypeTableStart(image):], image.ImageTypeTable)
	machine.MachineOutput = machine.MachineOutput[:0]
	machine.machinePrintCursor = 0
	machine.machineFormatSizeBytes = 0
	machine.MachineTestFailures = 0
	machine.machineTimeWaiting = false
	machine.MachineDepth = 0
	machine.heapReset()
}

// Run runs function entry with its frame at framePointer until it returns
// or the run stops, and returns the stop. machine.MachinePc holds the pc of
// the instruction that stopped.
func (machine *Machine) Run(entry uint32, framePointer uint32) Stop {
	image := machine.MachineImage
	machine.MachineDepth = 0
	machine.MachineFunction = entry
	machine.machineEntry = entry
	machine.MachinePc = 0
	machine.MachineFramePointer = framePointer
	machine.MachineStackPointer = framePointer + image.ImageFuncs[entry].FuncFrameSizeBytes
	if machine.MachineStackPointer > image.ImageStackSizeBytes || machine.MachineStackPointer < framePointer {
		machine.MachineStackPointer = framePointer
		machine.runStateCodeStopSet(StopStackOverflow)
		return StopStackOverflow
	}
	machine.machineResumePc = 0
	return machine.Resume()
}

// Resume continues a run after a resumable stop.
func (machine *Machine) Resume() Stop {
	if machine.machineTimeWaiting && !machine.clockWaitFinish() {
		machine.runStateCodeStopSet(StopProgramStopped)
		return StopProgramStopped
	}
	if !machine.machineRunStateParent {
		machine.MachineRunState.CxRunStateCodeSet(runstate.CxRunStateCodeInstructionsExecute)
	}
	for {
		stop := machine.loop()
		machine.machineResumePc--
		machine.MachinePc = machine.machineResumePc
		switch stop {
		case stopHostAbi:
			if machine.MachineRunState.CxRunStateShortCommandsShown() {
				stop = machine.hostAbiOpcodeShownRun()
			} else {
				stop = machine.hostAbiOpcodeRun()
			}
		case stopSlow:
			stop = machine.slow()
		}
		if stop != stopSlow {
			machine.runStateCodeStopSet(stop)
			return stop
		}
	}
}

// TestDescriptionBytes returns the message of the test that stopped the run, the
// bytes of a str in memory. It is empty for an empty or null str.
func (machine *Machine) TestDescriptionBytes() []byte {
	in := &machine.MachineImage.ImageFuncs[machine.MachineFunction].FuncCode[machine.MachinePc]
	address := in.InstrC
	if in.InstrMode&ir.InstrModeFrameC != 0 {
		address += machine.MachineFramePointer
	}
	return memoryStr(machine.MachineMemory, address)
}

// stopAt saves where the loop stopped. pc is one past the instruction, and
// Resume steps it back, out of the loop.
func (machine *Machine) stopAt(stop Stop, pc uint32, fp uint32, sp uint32) Stop {
	machine.machineResumePc = pc
	machine.MachineFramePointer = fp
	machine.MachineStackPointer = sp
	return stop
}
