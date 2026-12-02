package printer

import (
	"fmt"
	"runtime/debug"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	vm "github.com/skycoin/skycoin-cx/t3-cx-runtime-vm"
)

// VmStopMessage is what vm prints after the error string for stop.
func VmStopMessage(stop vm.Stop) string {
	return vm.StopMessages[stop]
}

// printerVmStopLine returns the file and line of the instruction machine
// stopped at, "" and 0 when it has none, as PreviousCXLineGet gives them.
func printerVmStopLine(machine *vm.Machine) (string, int) {
	image := machine.MachineImage
	line, found := ir.LineAt(image, machine.MachineFunction, machine.MachinePc)
	if !found {
		return "", 0
	}
	return image.ImageFileNames[line.LineFile], int(line.LineNumber)
}

// VmTestFailurePrint prints a failed test as assert in t4-cx-runtime-opcodes
// does.
func VmTestFailurePrint(machine *vm.Machine) {
	fileName, lineNumber := printerVmStopLine(machine)
	message := machine.TestMessage()
	if len(message) > 0 {
		fmt.Printf("%s: %d: result was not equal to the expected value; %s\n", fileName, lineNumber, message)
	} else {
		fmt.Printf("%s: %d: result was not equal to the expected value\n", fileName, lineNumber)
	}
}

// VmErrorPrint prints the runtime error vm stopped with as the old
// loop prints it, the call stack included. StackPrint reads the old
// program state, so the vm memory and frames are copied into prgrm first.
func VmErrorPrint(prgrm *ast.CXProgram, machine *vm.Machine, stop vm.Stop) {
	image := machine.MachineImage
	fileName, lineNumber := printerVmStopLine(machine)
	code := int(vm.StopExitCodes[stop])
	message := vm.StopMessages[stop]
	if stop == vm.StopHeapExhausted {
		message = ast.RuntimeOutOfMemory{RuntimeOutOfMemoryRequest: machine.MachineHeapRequest, RuntimeOutOfMemoryTaken: machine.MachineHeapPointer, RuntimeOutOfMemoryCap: valuetypes.Pointer(image.ImageHeapSize)}.Error()
	}
	fmt.Printf("%s, %s, %v", ErrorHeader(fileName, lineNumber), ast.ErrorString(code), message)

	end := ir.ImageDataEnd(image)
	if image.ImageHeapSize != 0 {
		// The stack print reads slices and strs on the heap.
		end += uint32(machine.MachineHeapSize)
		prgrm.Heap.Pointer, prgrm.Heap.Size = machine.MachineHeapPointer, machine.MachineHeapSize
		if len(prgrm.Memory) < int(end) {
			prgrm.Memory = append(prgrm.Memory, make([]byte, int(end)-len(prgrm.Memory))...)
		}
	}
	copy(prgrm.Memory, machine.MachineMemory[:end])
	depth := machine.MachineDepth
	for i := uint32(0); i < depth; i++ {
		frame := &machine.MachineFrames[i]
		prgrm.CallStack[i].Function = prgrm.CXProgramFunctionSlotGid(frame.FrameFunction)
		prgrm.CallStack[i].FramePointer = valuetypes.Pointer(frame.FramePointer)
	}
	prgrm.CallStack[depth].Function = prgrm.CXProgramFunctionSlotGid(machine.MachineFunction)
	prgrm.CallStack[depth].FramePointer = valuetypes.Pointer(machine.MachineFramePointer)
	prgrm.CallStackTop = valuetypes.Pointer(depth)
	prgrm.Stack.Pointer = valuetypes.Pointer(machine.MachineStackPointer)
	StackPrint(prgrm)

	if prgrm.ProgramDebugGoStack {
		debug.PrintStack()
	}
}
