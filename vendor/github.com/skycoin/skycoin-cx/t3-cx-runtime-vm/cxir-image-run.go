package vm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// ImageRunMemoryMax is the most memory an image sys/cxir runs may use, its
// stack, data segment and scratch. The machine that runs it is this size,
// made before the run (decision D153).
const ImageRunMemoryMax = 2 << 20

// cxirRun runs OpcodeCxirCxProgramImageRun on the block at sp. The image
// prints into the output of machine, so a full output or a flush stops
// machine at this instruction, which goes on with the image when the caller
// resumes.
func (machine *Machine) cxirRun() Stop {
	sp := machine.MachineStackPointer
	runner := machine.MachineImageRunner
	if runner == nil {
		valuetypes.I32Write(machine.MachineMemory, valuetypes.Pointer(sp+8), -1)
		return stopSlow
	}
	if !runner.imageRunnerActive && !runner.imageRunnerStart(machine.MachineImage, valuetypes.I64Read(machine.MachineMemory, valuetypes.Pointer(sp))) {
		valuetypes.I32Write(machine.MachineMemory, valuetypes.Pointer(sp+8), -1)
		return stopSlow
	}
	child := &runner.imageRunnerMachine
	child.MachineStopRequested = machine.MachineStopRequested
	child.MachineTerminal = machine.MachineTerminal
	child.MachineNet = machine.MachineNet
	child.MachineRunState = machine.MachineRunState
	child.MachineClockHostAbi = machine.MachineClockHostAbi
	child.machineFilesSet(machine.MachineFiles)
	child.MachineHeapFreeRatioMinimum = machine.MachineHeapFreeRatioMinimum
	child.MachineHeapFreeRatioMaximum = machine.MachineHeapFreeRatioMaximum
	child.MachineOutput = machine.MachineOutput
	stop, done, code := runner.imageRunnerResume()
	machine.MachineOutput = child.MachineOutput
	if !done {
		machine.machineResumePc = machine.MachinePc
		return stop
	}
	valuetypes.I32Write(machine.MachineMemory, valuetypes.Pointer(sp+8), code)
	return stopSlow
}

// cxirOpcodeRun runs the cxir opcode op on the block at offset, decision
// D153, with the images of store. current is the image the machine runs.
// Its frame is kilobytes, so it is never inlined into slow, whose stack every
// run carries and which overflowed the 4 KiB stack of cortex-m-qemu.
//
//go:noinline
func cxirOpcodeRun(op ir.Opcode, memory []byte, offset uint32, store *ir.ImageStore, current *ir.Image) {
	block := cxirBlock{memory: memory, at: offset}
	if store == nil {
		return
	}
	switch op {
	case ir.OpcodeCxirCxProgramImageCurrentGet:
		block.i64Write(store.ImageStoreImageCurrentGet(current))
	case ir.OpcodeCxirCxProgramImageCreate:
		block.i64Write(store.ImageStoreImageCreate())
	case ir.OpcodeCxirCxProgramImageFunctionCountGet:
		block.i32Write(store.ImageStoreFunctionCountGet(current, block.i64()))
	case ir.OpcodeCxirCxProgramImageEntryMainFunctionGet:
		block.i32Write(store.ImageStoreEntryMainFunctionGet(current, block.i64()))
	case ir.OpcodeCxirCxProgramImageEntryInitFunctionGet:
		block.i32Write(store.ImageStoreEntryInitFunctionGet(current, block.i64()))
	case ir.OpcodeCxirCxProgramImageStackSizeInBytesGet:
		block.i32Write(store.ImageStoreStackSizeInBytesGet(current, block.i64()))
	case ir.OpcodeCxirCxProgramImageDataStartGet:
		block.i32Write(store.ImageStoreSegmentStartGet(current, block.i64()))
	case ir.OpcodeCxirCxProgramImageDataRead:
		image, offset, buffer := block.i64(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreSegmentRead(current, image, offset, buffer))
	case ir.OpcodeCxirCxProgramImageDataWrite:
		image, offset, buffer := block.i64(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreSegmentWrite(image, offset, buffer))
	case ir.OpcodeCxirCxProgramImageFileEncode:
		image, buffer := block.i64(), block.bytes()
		block.i32Write(store.ImageStoreFileEncode(current, image, buffer))
	case ir.OpcodeCxirCxProgramImageFileDecode:
		buffer, bufferUsedBytes := block.bytes(), block.i32()
		imageGid := int64(-1)
		if bufferUsedBytes >= 0 && int(bufferUsedBytes) <= len(buffer) {
			imageGid = store.ImageStoreFileDecode(buffer[:bufferUsedBytes])
		}
		block.i64Write(imageGid)
	case ir.OpcodeCxirCxProgramFunctionNameGet:
		image, function := block.i64(), block.i32()
		block.i64Write(store.ImageStoreFunctionNameGet(current, image, function))
	case ir.OpcodeCxirCxProgramFunctionFrameSizeInBytesGet:
		image, function := block.i64(), block.i32()
		block.i32Write(store.ImageStoreFunctionFrameSizeInBytesGet(current, image, function))
	case ir.OpcodeCxirCxProgramFunctionInputCountGet:
		image, function := block.i64(), block.i32()
		block.i32Write(store.ImageStoreFunctionInputCountGet(current, image, function))
	case ir.OpcodeCxirCxProgramFunctionInputSlotRead:
		image, function, ordinal, slot := block.i64(), block.i32(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreFunctionInputSlotRead(current, image, function, ordinal, slot))
	case ir.OpcodeCxirCxProgramFunctionOutputCountGet:
		image, function := block.i64(), block.i32()
		block.i32Write(store.ImageStoreFunctionOutputCountGet(current, image, function))
	case ir.OpcodeCxirCxProgramFunctionOutputSlotRead:
		image, function, ordinal, slot := block.i64(), block.i32(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreFunctionOutputSlotRead(current, image, function, ordinal, slot))
	case ir.OpcodeCxirCxProgramFunctionLocalCountGet:
		image, function := block.i64(), block.i32()
		block.i32Write(store.ImageStoreFunctionLocalCountGet(current, image, function))
	case ir.OpcodeCxirCxProgramFunctionLocalRead:
		image, function, ordinal, local := block.i64(), block.i32(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreFunctionLocalRead(current, image, function, ordinal, local))
	case ir.OpcodeCxirCxProgramFunctionAppend:
		image, functionNameGid, frameSizeBytes := block.i64(), block.i64(), block.i32()
		block.i32Write(store.ImageStoreFunctionAppend(image, functionNameGid, frameSizeBytes))
	case ir.OpcodeCxirCxProgramFunctionInstructionCountGet:
		image, function := block.i64(), block.i32()
		block.i32Write(store.ImageStoreFunctionInstructionCountGet(current, image, function))
	case ir.OpcodeCxirCxProgramFunctionInstructionRead:
		image, function, pc, instruction := block.i64(), block.i32(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreFunctionInstructionRead(current, image, function, pc, instruction))
	case ir.OpcodeCxirCxProgramFunctionInstructionWrite:
		image, function, pc, instruction := block.i64(), block.i32(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreFunctionInstructionWrite(image, function, pc, instruction))
	case ir.OpcodeCxirCxProgramFunctionInstructionAppend:
		image, function, instruction := block.i64(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreFunctionInstructionAppend(image, function, instruction))
	case ir.OpcodeCxirCxOpcodeNameGet:
		block.i64Write(store.ImageStoreOpcodeNameGet(block.i32()))
	case ir.OpcodeCxirCxOpcodeByNameGet:
		block.i32Write(store.ImageStoreOpcodeByNameGet(block.i64()))
	case ir.OpcodeCxirCxOpcodeLibraryRequiredGet:
		required := ir.ImageStoreOpcodeLibraryRequiredGet(block.i32())
		wBool(memory, block.at, required)
	case ir.OpcodeCxirCxSourceLineAtProgramCounterRead:
		image, function, pc, line := block.i64(), block.i32(), block.i32(), block.bytes()
		block.i32Write(store.ImageStoreSourceLineAtProgramCounterRead(current, image, function, pc, line))
	case ir.OpcodeCxirCxSourceFileNameGet:
		image, sourceFile := block.i64(), block.i32()
		block.i64Write(store.ImageStoreSourceFileNameGet(current, image, sourceFile))
	case ir.OpcodeCxirCxProgramImageEntryMainFunctionSet:
		image, function := block.i64(), block.i32()
		block.i32Write(store.ImageStoreEntryMainFunctionSet(image, function))
	case ir.OpcodeCxirCxProgramLocalNameGet:
		image, localName := block.i64(), block.i32()
		block.i64Write(store.ImageStoreLocalNameGet(current, image, localName))
	case ir.OpcodeCxirCxStringPoolTextAppend:
		buffer, bufferUsedBytes := block.bytes(), block.i32()
		textGid := int64(0)
		if bufferUsedBytes >= 0 && int(bufferUsedBytes) <= len(buffer) {
			textGid = store.ImageStoreStringPoolTextAppend(buffer[:bufferUsedBytes])
		}
		block.i64Write(textGid)
	case ir.OpcodeCxirCxStringPoolTextRead:
		textGid, buffer := block.i64(), block.bytes()
		block.i32Write(store.ImageStoreStringPoolTextRead(textGid, buffer))
	case ir.OpcodeCxirCxProgramImageRelease:
		block.i32Write(store.ImageStoreImageRelease(block.i64()))
	}
}
