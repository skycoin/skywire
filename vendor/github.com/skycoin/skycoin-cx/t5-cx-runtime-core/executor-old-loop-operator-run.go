package core

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. An operator the old loop runs
	// for vm allocates on the heap of the machine, see docs/GarbageCollector.md "The vm".
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	vm "github.com/skycoin/skycoin-cx/t3-cx-runtime-vm"
	"github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-cxiropcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-metaopcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-reflectopcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-serializeopcodes"
)

// executorOldLoopOperatorRunner returns the vm.OldLoopOperatorRunner of a vm
// run of prgrm. The image keeps the memory layout of the old loop, so the
// operator runs on the memory of the machine: prgrm.Memory is that memory up
// to the heap size, with room up to the heap cap, and the heap pointer, size
// and pressure go over and back. A callback the operator makes runs on the
// old loop with its frame at the stack pointer of the machine, and returns to
// the call of the operator, which the first call of the old loop names.
// Nothing collects inside, as SequenceAllocate never collects and the loop of
// a callback does not tick. The OpcodeHeapCollect after the operator does.
// See docs/IR.md "Old loop operators".
// GCREACH: the heap pressure of the machine goes to the old loop and back, so
// the collector of the machine sees what the operator allocated.
func executorOldLoopOperatorRunner(prgrm *ast.CXProgram) vm.OldLoopOperatorRunner {
	return func(machine *vm.Machine, atomicOperatorIndex uint32, expressionIndex uint32) vm.Stop {
		image := machine.MachineImage
		heapStart := uint64(ir.ImageDataEnd(image))
		memory, heap, stackPointer := prgrm.Memory, prgrm.Heap, prgrm.Stack.Pointer
		call, callStackTop := prgrm.CallStack[0], prgrm.CallStackTop
		prgrm.CallStack[0] = ast.CXCall{Function: prgrm.CXProgramFunctionSlotGid(machine.MachineFunction), ExpressionIndex: int(expressionIndex), FramePointer: valuetypes.Pointer(machine.MachineFramePointer)}
		prgrm.CallStackTop = 0
		prgrm.Memory = machine.MachineMemory[: heapStart+uint64(machine.MachineHeapSizeBytes) : heapStart+uint64(image.ImageHeapSizeBytes)]
		prgrm.Heap.Pointer = machine.MachineHeapPointer
		prgrm.Heap.SizeBytes = machine.MachineHeapSizeBytes
		prgrm.Heap.Pressure = machine.MachineHeapPressure
		prgrm.Heap.Max = valuetypes.Pointer(image.ImageHeapSizeBytes)
		prgrm.Stack.Pointer = valuetypes.Pointer(machine.MachineStackPointer)
		ast.AtomicOperatorNativeRun(prgrm, int(atomicOperatorIndex), valuetypes.Pointer(machine.MachineFramePointer))
		machine.MachineHeapPointer = prgrm.Heap.Pointer
		machine.MachineHeapSizeBytes = prgrm.Heap.SizeBytes
		machine.MachineHeapPressure = prgrm.Heap.Pressure
		prgrm.Memory, prgrm.Heap, prgrm.Stack.Pointer = memory, heap, stackPointer
		prgrm.CallStack[0], prgrm.CallStackTop = call, callStackTop

		switch {
		case prgrm.RuntimeFaultRaised():
			return vm.StopOldLoopOperatorFault
		case prgrm.ProgramExitCalled:
			machine.MachineExitCode = prgrm.ProgramExitCode
			return vm.StopProgramExit
		case prgrm.ProgramStopped:
			return vm.StopProgramStopped
		}
		if prgrm.ProgramAssertFailed {
			// A failed test in a callback, which the old loop printed.
			prgrm.ProgramAssertFailed = false
			machine.MachineTestFailures++
		}
		return vm.StopReturn
	}
}

// executorOldLoopLibrariesShare gives the old loop the type table, image store
// and image of machine, so a callback an operator makes finds the types and
// images the program made on vm. It returns what takes them back. They are
// state the process shares, which a host gives to one program at a time.
func executorOldLoopLibrariesShare(prgrm *ast.CXProgram, machine *vm.Machine) (end func()) {
	image := machine.MachineImage
	if tableStart := ir.ImageTypeTableStart(image); len(image.ImageTypeTable) != 0 {
		tableEnd := ir.ImageScratchStart(image)
		executorTypeTableSet(ast.ReflectTable{ReflectTableBytes: machine.MachineMemory[tableStart:tableEnd:tableEnd], ReflectTableTypes: ast.ReflectTableBuild(prgrm).ReflectTableTypes})
	}
	if machine.MachineImageStore != nil {
		cxiropcodes.Library = cxiropcodes.LibraryState{LibraryImageStore: machine.MachineImageStore, LibraryImageRunner: machine.MachineImageRunner, LibraryImageCurrent: image}
	}
	if machine.MachineCompiler != nil {
		compileropcodes.Library.LibraryTypeTable = reflectopcodes.Library.LibraryTypeTable.ReflectTableBytes
		compileropcodes.Library.LibraryImageStore = machine.MachineImageStore
	}
	return func() {
		executorTypeTableSet(ast.ReflectTable{})
		cxiropcodes.Library = cxiropcodes.LibraryState{}
		compileropcodes.Library.LibraryTypeTable, compileropcodes.Library.LibraryImageStore = nil, nil
	}
}

// executorTypeTableSet gives the reflect, serialize and meta libraries of the
// old loop the type table of a program.
func executorTypeTableSet(table ast.ReflectTable) {
	reflectopcodes.Library.LibraryTypeTable = table
	serializeopcodes.LibraryPrepare(table)
	metaopcodes.LibraryPrepare(table)
}
