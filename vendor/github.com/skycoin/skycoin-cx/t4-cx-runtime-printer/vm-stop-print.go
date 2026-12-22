package printer

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	vm "github.com/skycoin/skycoin-cx/t3-cx-runtime-vm"
)

// VmStopDescription is what vm prints after the error string for stop.
func VmStopDescription(stop vm.Stop) vm.StopDescriptionText {
	return vm.StopDescriptions[stop]
}

// printerVmStopLine returns the file and line of the instruction machine
// stopped at, "" and 0 when it has none, as PreviousCXLineGet gives them.
func printerVmStopLine(machine *vm.Machine) (ast.CXSourceFilePathText, int) {
	image := machine.MachineImage
	line, found := ir.LineAt(image, machine.MachineFunction, machine.MachinePc)
	if !found {
		return "", 0
	}
	return ast.CXSourceFilePathText(image.ImageFileNames[line.LineFile]), int(line.LineSourceIndex)
}

// VmTestFailurePrint prints a failed test as assert in t4-cx-runtime-opcodes
// does.
func VmTestFailurePrint(machine *vm.Machine) {
	VmTestFailureWrite(os.Stdout, machine)
}

// VmTestFailureWrite writes a failed test to out as VmTestFailurePrint
// prints it.
func VmTestFailureWrite(out io.Writer, machine *vm.Machine) {
	fileName, lineSourceIndex := printerVmStopLine(machine)
	testDescription := machine.TestDescriptionBytes()
	if len(testDescription) > 0 {
		printerTextWrite(out, fmt.Sprintf("%s: %d: result was not equal to the expected value; %s\n", fileName, lineSourceIndex, testDescription))
	} else {
		printerTextWrite(out, fmt.Sprintf("%s: %d: result was not equal to the expected value\n", fileName, lineSourceIndex))
	}
}

// printerTextWrite writes text to out. A failed write is dropped, as a
// failed print is.
func printerTextWrite(out io.Writer, text string) {
	if _, err := io.WriteString(out, text); err != nil {
		return
	}
}

// VmErrorPrint prints the runtime error vm stopped with as the old
// loop prints it, the call stack included. StackPrint reads the old
// program state, so the vm memory and frames are copied into prgrm first.
func VmErrorPrint(prgrm *ast.CXProgram, machine *vm.Machine, stop vm.Stop) {
	image := machine.MachineImage
	fileName, lineSourceIndex := printerVmStopLine(machine)
	code := int(vm.StopExitCodes[stop])
	var stopDescription any = vm.StopDescriptions[stop]
	stackPrint := true
	switch stop {
	case vm.StopHeapExhausted:
		stopDescription = vm.StopDescriptionText(ast.RuntimeOutOfMemory{RuntimeOutOfMemoryRequest: machine.MachineHeapRequest, RuntimeOutOfMemoryTaken: machine.MachineHeapPointer, RuntimeOutOfMemoryCap: valuetypes.Pointer(image.ImageHeapSizeBytes)}.Error())
	case vm.StopOldLoopOperatorFault:
		// The operator ran on the old loop, which recorded the error.
		record := &prgrm.RuntimeError
		code, stopDescription, stackPrint = record.RuntimeErrorRecordCode, record.RuntimeErrorRecordPanicValue, record.RuntimeErrorRecordStackPrint
	}
	printerTextWrite(prgrm.ProgramStdoutWriterOf(), fmt.Sprintf("%s, %s, %v", ErrorHeader(fileName, lineSourceIndex), ast.ErrorString(code), stopDescription))
	if !stackPrint {
		return
	}

	end := ir.ImageDataEnd(image)
	if image.ImageHeapSizeBytes != 0 {
		// The stack print reads slices and strs on the heap.
		end += uint32(machine.MachineHeapSizeBytes)
		prgrm.Heap.Pointer, prgrm.Heap.SizeBytes = machine.MachineHeapPointer, machine.MachineHeapSizeBytes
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
