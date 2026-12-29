// Package vm runs an ir.Image, step 5 of skycoin/skycoin-cx#408. A Machine
// owns the memory, a fixed frame array and an output buffer, all sized
// before the run. A run allocates nothing and uses no string or fmt, and
// an interface only for the host commands of the file opcodes. It stops
// with a Stop code and a pc, and the caller prints errors from the image's
// line and name tables.
package vm

import (
	"strconv"
	"unsafe"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-cipherstate"
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// stopSlow hands an instruction from the loop to the slow path. It never
// leaves the package.
const stopSlow = StopCount

// stopHostAbi hands a command or a clock opcode from the loop to hostAbiOpcodeRun,
// past the slow path. It never leaves the package.
const stopHostAbi = StopCount + 1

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
	StopOldLoopOperatorFault:     valuetypes.CXRuntimeError,
	StopFunctionValueNil:         valuetypes.CXRuntimeError,
	StopHostAbiEnded:             valuetypes.CXRuntimeError,
	StopTimeWait:                 valuetypes.CXSuccess,
}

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
	// The text of ast.RuntimeFunctionValueNil, which the old loop prints.
	StopFunctionValueNil: "runtime error: call of a nil function value",
	StopHostAbiEnded:     StopDescriptionText(hostabi.CommandHostEnded{}.Error()),
}

// Resumable reports whether the caller may Resume after stop.
func Resumable(stop Stop) bool {
	return stop == StopOutputFull || stop == StopTestFailed || stop == StopOutputFlush || stop == StopTimeWait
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

// indexStop is the stop of an index that failed its check, negative or past
// the end, as the old loop tells them apart.
func indexStop(index int32) Stop {
	if index < 0 {
		return StopIndexNegative
	}
	return StopIndexOutOfRange
}
