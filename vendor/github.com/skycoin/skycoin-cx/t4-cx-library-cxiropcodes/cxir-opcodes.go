// Package cxiropcodes holds the old loop form of the cxir library, the
// opcodes of opcodetable.OpcodeGroupCxir (decision D153). They read the
// image of the running program, which the old loop lowers once before the
// run, and build, encode, decode and run images in an ir.ImageStore whose
// room is fixed before the run. The vm runs the same store itself.
package cxiropcodes

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	vm "github.com/skycoin/skycoin-cx/t3-cx-runtime-vm"
)

// LibraryState is the state of the cxir library in one run, see D139
// on #412. LibraryImageCurrent is the image of the running program, nil
// when it does not lower.
type LibraryState struct {
	LibraryImageStore   *ir.ImageStore
	LibraryImageRunner  *vm.ImageRunner
	LibraryImageCurrent *ir.Image
}

// LibraryStateRelease drops the images.
func (state *LibraryState) LibraryStateRelease() {
	*state = LibraryState{}
}

// LibraryStateOf returns the cxir state of the run of prgrm, an empty one
// when nothing prepared it.
func LibraryStateOf(prgrm *ast.CXProgram) *LibraryState {
	state, found := prgrm.CxRunState.CxRunStateLibraries[opcodetable.LibraryCodeCxir].(*LibraryState)
	if !found {
		state = &LibraryState{}
		prgrm.CxRunState.CxRunStateLibraries[opcodetable.LibraryCodeCxir] = state
	}
	return state
}

// LibraryPrepare makes the store and runner of prgrm, a program that enables
// operations, before the old loop runs it. current is its image, nil when
// it has none.
func LibraryPrepare(prgrm *ast.CXProgram, current *ir.Image, operations *opcodetable.OpcodeSet) {
	store := ir.ImageStoreNew(ir.ImageStoreRoomDefault)
	if current != nil {
		store.ImageStoreCurrentSet(current)
	}
	*LibraryStateOf(prgrm) = LibraryState{LibraryImageStore: store, LibraryImageRunner: vm.ImageRunnerNew(store, operations), LibraryImageCurrent: current}
}

// cxValueBytes returns the memory of a value or buffer input, nil when it
// lies outside memory.
func cxValueBytes(prgrm *ast.CXProgram, cxValue *ast.CXValue) []byte {
	end := uint64(cxValue.Offset) + uint64(cxValue.SizeBytes)
	if end > uint64(len(prgrm.Memory)) {
		return nil
	}
	return prgrm.Memory[cxValue.Offset:end]
}

// outputWriterOf returns what writes the output of an image the old loop
// runs for prgrm to its standard output. A failed write is ignored, as the
// prints of the old loop ignore it.
func outputWriterOf(prgrm *ast.CXProgram) func(text []byte) {
	return func(text []byte) {
		if _, err := prgrm.ProgramStdoutWriterOf().Write(text); err != nil {
			return
		}
	}
}

func store(prgrm *ast.CXProgram) *ir.ImageStore {
	return LibraryStateOf(prgrm).LibraryImageStore
}

func current(prgrm *ast.CXProgram) *ir.Image {
	return LibraryStateOf(prgrm).LibraryImageCurrent
}

func OpCxProgramImageCurrentGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, store(prgrm).ImageStoreImageCurrentGet(current(prgrm)))
}

func OpCxProgramImageCreate(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, store(prgrm).ImageStoreImageCreate())
}

func OpCxProgramImageFunctionCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionCountGet(current(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxProgramImageEntryMainFunctionGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreEntryMainFunctionGet(current(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxProgramImageEntryInitFunctionGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreEntryInitFunctionGet(current(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxProgramImageStackSizeInBytesGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreStackSizeInBytesGet(current(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxProgramImageDataStartGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreSegmentStartGet(current(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxProgramImageDataRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreSegmentRead(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), cxValueBytes(prgrm, &inputs[2])))
}

func OpCxProgramImageDataWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreSegmentWrite(inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), cxValueBytes(prgrm, &inputs[2])))
}

func OpCxProgramImageFileEncode(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFileEncode(current(prgrm), inputs[0].I64Get(prgrm), cxValueBytes(prgrm, &inputs[1])))
}

// OpCxProgramImageFileDecode decodes the first bufferUsedBytes bytes of the buffer,
// -1 when bufferUsedBytes is outside it.
func OpCxProgramImageFileDecode(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, bufferUsedBytes := cxValueBytes(prgrm, &inputs[0]), inputs[1].I32Get(prgrm)
	if bufferUsedBytes < 0 || int(bufferUsedBytes) > len(buffer) {
		outputs[0].I64Set(prgrm, -1)
		return
	}
	outputs[0].I64Set(prgrm, store(prgrm).ImageStoreFileDecode(buffer[:bufferUsedBytes]))
}

// OpCxProgramImageRun runs the image to its end, its prints after the
// prints of the program so far.
func OpCxProgramImageRun(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, LibraryStateOf(prgrm).LibraryImageRunner.ImageRunnerRun(current(prgrm), inputs[0].I64Get(prgrm), &prgrm.ProgramTerminal, prgrm.ProgramNet, &prgrm.ProgramFiles, &prgrm.CxRunState, prgrm.ProgramHostAbi, outputWriterOf(prgrm)))
}

func OpCxProgramFunctionNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, store(prgrm).ImageStoreFunctionNameGet(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxProgramFunctionFrameSizeInBytesGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionFrameSizeInBytesGet(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxProgramFunctionInputCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionInputCountGet(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxProgramFunctionInputSlotRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionInputSlotRead(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm), cxValueBytes(prgrm, &inputs[3])))
}

func OpCxProgramFunctionOutputCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionOutputCountGet(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxProgramFunctionOutputSlotRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionOutputSlotRead(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm), cxValueBytes(prgrm, &inputs[3])))
}

func OpCxProgramFunctionLocalCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionLocalCountGet(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxProgramFunctionLocalRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionLocalRead(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm), cxValueBytes(prgrm, &inputs[3])))
}

func OpCxProgramFunctionAppend(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionAppend(inputs[0].I64Get(prgrm), inputs[1].I64Get(prgrm), inputs[2].I32Get(prgrm)))
}

func OpCxProgramFunctionInstructionCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionInstructionCountGet(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxProgramFunctionInstructionRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionInstructionRead(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm), cxValueBytes(prgrm, &inputs[3])))
}

func OpCxProgramFunctionInstructionWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionInstructionWrite(inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm), cxValueBytes(prgrm, &inputs[3])))
}

func OpCxProgramFunctionInstructionAppend(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreFunctionInstructionAppend(inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), cxValueBytes(prgrm, &inputs[2])))
}

func OpCxOpcodeNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, store(prgrm).ImageStoreOpcodeNameGet(inputs[0].I32Get(prgrm)))
}

func OpCxOpcodeByNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreOpcodeByNameGet(inputs[0].I64Get(prgrm)))
}

func OpCxOpcodeLibraryRequiredGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, ir.ImageStoreOpcodeLibraryRequiredGet(inputs[0].I32Get(prgrm)))
}

func OpCxSourceLineAtProgramCounterRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreSourceLineAtProgramCounterRead(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm), cxValueBytes(prgrm, &inputs[3])))
}

func OpCxSourceFileNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, store(prgrm).ImageStoreSourceFileNameGet(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxProgramImageEntryMainFunctionSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreEntryMainFunctionSet(inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxProgramLocalNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, store(prgrm).ImageStoreLocalNameGet(current(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

// OpCxStringPoolTextAppend names the first bufferUsedBytes bytes of the buffer, 0
// when bufferUsedBytes is outside it.
func OpCxStringPoolTextAppend(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	buffer, bufferUsedBytes := cxValueBytes(prgrm, &inputs[0]), inputs[1].I32Get(prgrm)
	if bufferUsedBytes < 0 || int(bufferUsedBytes) > len(buffer) {
		outputs[0].I64Set(prgrm, 0)
		return
	}
	outputs[0].I64Set(prgrm, store(prgrm).ImageStoreStringPoolTextAppend(buffer[:bufferUsedBytes]))
}

func OpCxStringPoolTextRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreStringPoolTextRead(inputs[0].I64Get(prgrm), cxValueBytes(prgrm, &inputs[1])))
}

// OpCxProgramImageRelease frees a writable image for the next create,
// decode or compile, 0 or -1 (D152).
func OpCxProgramImageRelease(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, store(prgrm).ImageStoreImageRelease(inputs[0].I64Get(prgrm)))
}
