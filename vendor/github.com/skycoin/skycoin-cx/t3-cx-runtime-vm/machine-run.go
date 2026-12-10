// Package vm runs an ir.Image, step 5 of skycoin/skycoin-cx#408. A Machine
// owns the memory, a fixed frame array and an output buffer, all sized
// before the run. A run allocates nothing and uses no string or fmt, and
// an interface only for the host commands of the file opcodes. It stops
// with a Stop code and a pc, and the caller prints errors from the image's
// line and name tables.
package vm

import (
	"strconv"
	"sync/atomic"
	"unsafe"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-cipherstate"
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// Stop says why a run returned.
type Stop uint32

const (
	// StopReturn is the entry function returning.
	StopReturn Stop = iota
	// StopOutputFull asks the caller to drain MachineOutput, then Resume.
	StopOutputFull
	// StopTestFailed is a failed test. MachineTestFailures counts it and
	// TestDescriptionBytes returns its description. The caller prints it, then Resume.
	StopTestFailed
	// StopDivideByZero is an integer division or modulo by zero.
	StopDivideByZero
	// StopStackOverflow is a frame that does not fit in the stack, or a
	// call nested deeper than ir.ImageCallDepthMax.
	StopStackOverflow
	// StopOpcodeInvalid is an opcode the machine does not run.
	StopOpcodeInvalid
	// StopIndexNegative is an array index below 0, which the old loop
	// rejects in types.I32ToPtrCast.
	StopIndexNegative
	// StopAddressInvalid is a computed address or a str outside the stack,
	// the data segment and the heap.
	StopAddressInvalid
	// StopOutputFlush asks the caller to write MachineOutput and wait until
	// it is written, the flush of the program, then Resume (decision D142).
	StopOutputFlush
	// StopIndexOutOfRange is an array index at or past the length of the
	// array, the error the old loop gives for a slice index.
	StopIndexOutOfRange
	// StopCipherHashStateInvalid is a cipher hash state handle that names
	// no taken state.
	StopCipherHashStateInvalid
	// StopCipherHashStateTableFull is a new cipher hash state when every
	// state is taken.
	StopCipherHashStateTableFull
	// StopNetReplayRecordMismatch is a net update the replay record does not
	// hold, or one that names a socket the program did not open.
	StopNetReplayRecordMismatch
	// StopHeapExhausted is an allocation past the heap cap, the out of memory
	// error of the old loop. MachineHeapRequest holds the bytes it asked for.
	StopHeapExhausted
	// StopStrParseInvalid is a str that string.ParseDecimalI32,
	// string.ParseDecimalI64 or string.ParseFloatF64 cannot parse, the
	// runtime error the old loop raises with the code CXRuntimeError.
	StopStrParseInvalid
	// StopProgramExit is os.Exit. MachineExitCode holds its code, which the host
	// exits with once the output is written.
	StopProgramExit
	// StopProgramStopped is a run its host stopped through MachineStopRequested,
	// seen at a backward jump. It prints nothing.
	StopProgramStopped
	// StopCount is one past the last Stop.
	StopCount
)

// stopSlow hands an instruction from the loop to the slow path. It never
// leaves the package.
const stopSlow = StopCount

// StopExitCodes is the process exit code of each Stop, the code the old loop
// exits with for the same failure. Read only.
var StopExitCodes = [StopCount]int32{
	StopReturn:                   valuetypes.CXSuccess,
	StopOutputFull:               valuetypes.CXSuccess,
	StopTestFailed:               valuetypes.CXSuccess,
	StopDivideByZero:             valuetypes.CXRuntimeError,
	StopStackOverflow:            valuetypes.CXRuntimeStackOverflowError,
	StopOpcodeInvalid:            valuetypes.CXRuntimeNotImplemented,
	StopIndexNegative:            valuetypes.CXRuntimeInvalidCast,
	StopIndexOutOfRange:          valuetypes.CXRuntimeSliceIndexOutOfRange,
	StopAddressInvalid:           valuetypes.CXRuntimeError,
	StopOutputFlush:              valuetypes.CXSuccess,
	StopCipherHashStateInvalid:   valuetypes.CXRuntimeError,
	StopCipherHashStateTableFull: valuetypes.CXRuntimeError,
	StopNetReplayRecordMismatch:  valuetypes.CXRuntimeError,
	StopHeapExhausted:            valuetypes.CXRuntimeHeapExhaustedError,
	StopStrParseInvalid:          valuetypes.CXRuntimeError,
	StopProgramExit:              valuetypes.CXSuccess,
	StopProgramStopped:           valuetypes.CXRuntimeStopped,
}

// StopDescriptionText is what vm prints after the error string for a stop.
type StopDescriptionText string

// StopDescriptions is what vm prints after the error string for each error
// stop, the value the panic of the old loop carried. Read only.
var StopDescriptions = [StopCount]StopDescriptionText{
	StopDivideByZero:             "runtime error: integer divide by zero",
	StopStackOverflow:            opcodetable.StackOverflowError,
	StopOpcodeInvalid:            "invalid image opcode",
	StopIndexNegative:            StopDescriptionText(strconv.Itoa(valuetypes.CXRuntimeInvalidCast)),
	StopIndexOutOfRange:          StopDescriptionText(strconv.Itoa(valuetypes.CXRuntimeSliceIndexOutOfRange)),
	StopAddressInvalid:           "address outside the stack and data segment",
	StopCipherHashStateInvalid:   StopDescriptionText(cipherstate.HashStateInvalid{}.Error()),
	StopCipherHashStateTableFull: StopDescriptionText(cipherstate.HashStateTableFull{}.Error()),
	StopNetReplayRecordMismatch:  "the net replay record has no such update, or one of its entries names a socket the program did not open",
	StopHeapExhausted:            "out of memory",
	StopStrParseInvalid:          StopDescriptionText(strconv.Itoa(valuetypes.CXRuntimeError)),
}

// Resumable reports whether the caller may Resume after stop.
func Resumable(stop Stop) bool {
	return stop == StopOutputFull || stop == StopTestFailed || stop == StopOutputFlush
}

// Frame is a caller saved by a call. FramePc is where it continues.
type Frame struct {
	FrameFunction uint32
	FramePc       uint32
	FramePointer  uint32
}

// The build fails here when Frame is not three uint32, 12 bytes (#418).
var _ = [1]struct{}{}[unsafe.Sizeof(Frame{})-12]

// MachineOutputMin is the smallest output buffer. Every print fits in it.
const MachineOutputMin = 512

// machinePrintMax is the most bytes one print appends, a float64 in the
// printf %f form with 16 decimals, 327 bytes, and a new line. A str or text
// print writes what fits and goes on after the caller drains the output.
const machinePrintMax = 336

// machinePointerSizeBytes is the size of a pointer in memory.
const machinePointerSizeBytes = uint32(valuetypes.PointerSizeBytes)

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
	MachineHostProvider  hostcommand.Provider
	machineCommand       hostcommand.Command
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
	MachineStopRequested      *atomic.Bool
	machineStopRequestedNever atomic.Bool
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
	MachineProgramRun ProgramRunner
	// MachineExtensionCall runs the vm form of a registered function for
	// OpcodeExtensionCall, set by the host, nil where none is registered.
	MachineExtensionCall ExtensionCallRunner
	// machinePath holds the cleaned path of a file opcode.
	machinePath []byte
	// machineWriteSizeHeaderBytes holds the length os.WriteStr writes before
	// the bytes, as 8 little endian bytes.
	machineWriteSizeHeaderBytes [8]byte
}

// ProgramRunner runs command in directory as osproc.Run does and returns its
// run error, exit code and output, valid until the next call.
type ProgramRunner func(command []byte, outputSizeMaxBytes int32, timeoutMilliseconds int32, directory []byte) (runError int32, exitCode int32, output []byte)

// ExtensionCallRunner runs the vm form of the registered function index on
// the block at block of memory and reports false when it has none.
type ExtensionCallRunner func(index uint32, memory []byte, block uint32) bool

// CompilerOpcodeRunner runs the sys/compiler opcode op on the block at
// offset of memory, decision D152. table is the address of the type table
// of reflect and store holds the images. vm does not link the Go compiler,
// so cx gives the machine a runner that does.
type CompilerOpcodeRunner func(op ir.Opcode, memory []byte, offset uint32, table uint32, store *ir.ImageStore)

// MachineNew sizes the memory of a machine for image and gives it an output
// buffer of outputSizeBytes bytes, at least MachineOutputMin.
func MachineNew(image *ir.Image, outputSizeBytes int) *Machine {
	machine := &Machine{MachineImage: image}
	machine.machineDataEnd = ir.ImageDataEnd(image)
	machine.MachineHostProvider = machineHostProviderDefault()
	machine.MachineHeapFreeRatioMinimum = opcodetable.MinHeapFreeRatio
	machine.MachineHeapFreeRatioMaximum = opcodetable.MaxHeapFreeRatio
	machine.MachineStopRequested = &machine.machineStopRequestedNever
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

// Reset clears the stack, the output and the test count and reloads the data
// segment and the heap.
func (machine *Machine) Reset() {
	image := machine.MachineImage
	clear(machine.MachineMemory[:image.ImageDataStart])
	copy(machine.MachineMemory[image.ImageDataStart:machine.machineDataEnd], image.ImageData)
	machine.MachineOutput = machine.MachineOutput[:0]
	machine.machinePrintCursor = 0
	machine.machineFormatSizeBytes = 0
	machine.MachineTestFailures = 0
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
	machine.MachinePc = 0
	machine.MachineFramePointer = framePointer
	machine.MachineStackPointer = framePointer + image.ImageFuncs[entry].FuncFrameSizeBytes
	if machine.MachineStackPointer > image.ImageStackSizeBytes || machine.MachineStackPointer < framePointer {
		machine.MachineStackPointer = framePointer
		return StopStackOverflow
	}
	machine.machineResumePc = 0
	return machine.Resume()
}

// Resume continues a run after a resumable stop.
func (machine *Machine) Resume() Stop {
	for {
		stop := machine.loop()
		machine.machineResumePc--
		machine.MachinePc = machine.machineResumePc
		if stop == stopSlow {
			stop = machine.slow()
		}
		if stop != stopSlow {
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

// memoryStr returns the bytes of the str at address, nil for a null str or
// one outside memory.
func memoryStr(mem []byte, address uint32) []byte {
	memorySizeBytes := uint64(len(mem))
	if uint64(address)+uint64(valuetypes.PointerSizeBytes) > memorySizeBytes {
		return nil
	}
	heapObjectAddress := uint64(valuetypes.PtrRead(mem, valuetypes.Pointer(address)))
	if heapObjectAddress == 0 || heapObjectAddress+uint64(valuetypes.ObjectHeaderSizeBytes) > memorySizeBytes {
		return nil
	}
	objectSizeBytes := uint64(valuetypes.ObjectSizeRead(mem, valuetypes.Pointer(heapObjectAddress)))
	if objectSizeBytes < uint64(valuetypes.ObjectHeaderSizeBytes) || heapObjectAddress+objectSizeBytes > memorySizeBytes {
		return nil
	}
	return mem[heapObjectAddress+uint64(valuetypes.ObjectHeaderSizeBytes) : heapObjectAddress+objectSizeBytes]
}

// stopAt saves where the loop stopped. pc is one past the instruction, and
// Resume steps it back, out of the loop.
func (machine *Machine) stopAt(stop Stop, pc uint32, fp uint32, sp uint32) Stop {
	machine.machineResumePc = pc
	machine.MachineFramePointer = fp
	machine.MachineStackPointer = sp
	return stop
}

// indexStop is the stop of an index that failed its check, negative or past
// the end, as the old loop tells them apart.
func indexStop(index int32) Stop {
	if index < 0 {
		return StopIndexNegative
	}
	return StopIndexOutOfRange
}
