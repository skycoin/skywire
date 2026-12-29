//go:build cxfx

package graphics

import (
	"fmt"
	"image/gif"

	"github.com/skycoin/skycoin-cx/t0-cx-host-glfw"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// The sizes of the handle tables. A program that creates more than a table
// holds fails with an assert, see #432.
const (
	WindowCountMax         = 16
	FontCountMax           = 64
	TexturePixelsCountMax  = 256
	GifCountMax            = 64
	CallbackI32I32CountMax = 256
	// CallbackInputCountMax is the most inputs an event callback takes,
	// the 7 of the mouse callback.
	CallbackInputCountMax = 7
	// TextBufferSizeInitial is the first size of the scratch a GL name is
	// copied into to end it with a NUL.
	TextBufferSizeInitial = 256
)

// VIOLATION: state outside State. Owner: t5-cx-library-graphics; GLFW and GL are per process, see D45.
// VIOLATION HOST-126: H, one text buffer for the GL calls of all programs of the process. It moves to cx-host.
var cxfxState State

// cxfxTableIndexAssertFailure ends the run for an index out of its table's
// range or naming a freed or never created slot.
// STRHOT REPORTER: builds the assert text of a bad index from the integers, #412.
func cxfxTableIndexAssertFailure(run *assert.RunInvariantState, kind CxfxTableKind, tableIndex int32) {
	var names = [...]string{"window", "font", "texture pixels", "gif", "callback"}
	assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("cxfx %s handle %d is out of range, freed or never created", names[kind], tableIndex)))
}

// cxfxTableFullAssertFailure ends the run when a table has no free slot.
// STRHOT REPORTER: builds the assert text of a full table from the integers, #412.
func cxfxTableFullAssertFailure(run *assert.RunInvariantState, kind CxfxTableKind, count int) {
	var names = [...]string{"window", "font", "texture pixels", "gif", "callback"}
	assert.RunInvariantTrue(run, false, assert.ViolationText(fmt.Sprintf("cxfx %s table is full, it holds %d", names[kind], count)))
}

func cxfxWindowGet(prgrm *ast.CXProgram, windowIndex int32) *glfw.Window {
	state := runStateOf(prgrm)
	if uint32(windowIndex) >= WindowCountMax || state.CxfxWindowTable[windowIndex] == nil {
		cxfxTableIndexAssertFailure(&prgrm.CxIrState.CxIrStateRunInvariant, CxfxTableKindWindow, windowIndex)
	}
	return state.CxfxWindowTable[windowIndex]
}

func cxfxWindowAdd(prgrm *ast.CXProgram, window *glfw.Window) int32 {
	state := runStateOf(prgrm)
	for windowIndex := range state.CxfxWindowTable {
		if state.CxfxWindowTable[windowIndex] == nil {
			state.CxfxWindowTable[windowIndex] = window
			return int32(windowIndex)
		}
	}
	cxfxTableFullAssertFailure(&prgrm.CxIrState.CxIrStateRunInvariant, CxfxTableKindWindow, WindowCountMax)
	return -1
}

func cxfxTexturePixelsGet(prgrm *ast.CXProgram, texturePixelsIndex int32) *TexturePixels {
	state := runStateOf(prgrm)
	if uint32(texturePixelsIndex) >= TexturePixelsCountMax || state.CxfxTexturePixelsTable[texturePixelsIndex].TexturePixelsValues == nil {
		cxfxTableIndexAssertFailure(&prgrm.CxIrState.CxIrStateRunInvariant, CxfxTableKindTexturePixels, texturePixelsIndex)
	}
	return &state.CxfxTexturePixelsTable[texturePixelsIndex]
}

func cxfxTexturePixelsAdd(prgrm *ast.CXProgram, pixels TexturePixels) int32 {
	state := runStateOf(prgrm)
	for texturePixelsIndex := range state.CxfxTexturePixelsTable {
		if state.CxfxTexturePixelsTable[texturePixelsIndex].TexturePixelsValues == nil {
			state.CxfxTexturePixelsTable[texturePixelsIndex] = pixels
			return int32(texturePixelsIndex)
		}
	}
	cxfxTableFullAssertFailure(&prgrm.CxIrState.CxIrStateRunInvariant, CxfxTableKindTexturePixels, TexturePixelsCountMax)
	return -1
}

func cxfxGifGet(prgrm *ast.CXProgram, gifIndex int32) *gif.GIF {
	state := runStateOf(prgrm)
	if uint32(gifIndex) >= GifCountMax || state.CxfxGifTable[gifIndex] == nil {
		cxfxTableIndexAssertFailure(&prgrm.CxIrState.CxIrStateRunInvariant, CxfxTableKindGif, gifIndex)
	}
	return state.CxfxGifTable[gifIndex]
}

func cxfxGifAdd(prgrm *ast.CXProgram, animation *gif.GIF) int32 {
	state := runStateOf(prgrm)
	for gifIndex := range state.CxfxGifTable {
		if state.CxfxGifTable[gifIndex] == nil {
			state.CxfxGifTable[gifIndex] = animation
			return int32(gifIndex)
		}
	}
	cxfxTableFullAssertFailure(&prgrm.CxIrState.CxIrStateRunInvariant, CxfxTableKindGif, GifCountMax)
	return -1
}

func cxfxCallbackI32I32Get(prgrm *ast.CXProgram, callbackIndex int32) ast.CXFunctionGid {
	state := runStateOf(prgrm)
	if uint32(callbackIndex) >= uint32(state.CxfxCallbackI32I32Count) {
		cxfxTableIndexAssertFailure(&prgrm.CxIrState.CxIrStateRunInvariant, CxfxTableKindCallbackI32I32, callbackIndex)
	}
	return state.CxfxCallbackI32I32Table[callbackIndex]
}

func cxfxCallbackI32I32Add(prgrm *ast.CXProgram, function ast.CXFunctionGid) int32 {
	state := runStateOf(prgrm)
	callbackIndex := state.CxfxCallbackI32I32Count
	if callbackIndex >= CallbackI32I32CountMax {
		cxfxTableFullAssertFailure(&prgrm.CxIrState.CxIrStateRunInvariant, CxfxTableKindCallbackI32I32, CallbackI32I32CountMax)
	}
	state.CxfxCallbackI32I32Table[callbackIndex] = function
	state.CxfxCallbackI32I32Count++
	return callbackIndex
}

// cxfxTextBufferEnsure returns the text scratch with at least sizeBytes
// bytes. It grows only for a longer text than any before.
// GCREACH: grows the scratch on a text longer than any before, see
// docs/GarbageCollector.md.
func cxfxTextBufferEnsure(sizeBytes int) []byte {
	if sizeBytes > len(cxfxState.CxfxTextBuffer) {
		capacity := TextBufferSizeInitial
		for capacity < sizeBytes {
			capacity *= 2
		}
		cxfxState.CxfxTextBuffer = make([]byte, capacity)
	}
	return cxfxState.CxfxTextBuffer
}

// cxfxTextNulTerminated copies a GL name into the scratch with a NUL after it
// and returns the C string.
func cxfxTextNulTerminated(text []byte) *uint8 {
	buffer := cxfxTextBufferEnsure(len(text) + 1)
	copy(buffer, text)
	buffer[len(text)] = 0
	return &buffer[0]
}

// cxfxCallbackInputsI32 writes inputValue as input index of an event callback.
func cxfxCallbackInputsI32(prgrm *ast.CXProgram, index int, inputValue int32) {
	state := runStateOf(prgrm)
	valuetypes.I32Write(state.CxfxCallbackInputBytes[index][:], 0, inputValue)
	state.CxfxCallbackInputs[index] = state.CxfxCallbackInputBytes[index][:4]
}

// cxfxCallbackInputsI64 writes inputValue as input index of an event callback.
func cxfxCallbackInputsI64(prgrm *ast.CXProgram, index int, inputValue int64) {
	state := runStateOf(prgrm)
	valuetypes.I64Write(state.CxfxCallbackInputBytes[index][:], 0, inputValue)
	state.CxfxCallbackInputs[index] = state.CxfxCallbackInputBytes[index][:8]
}

// cxfxCallbackInputsF64 writes inputValue as input index of an event callback.
func cxfxCallbackInputsF64(prgrm *ast.CXProgram, index int, inputValue float64) {
	state := runStateOf(prgrm)
	valuetypes.F64Write(state.CxfxCallbackInputBytes[index][:], 0, inputValue)
	state.CxfxCallbackInputs[index] = state.CxfxCallbackInputBytes[index][:8]
}

// cxfxCallPoolReset empties the call pool for a new opcode call and returns
// it.
func cxfxCallPoolReset(prgrm *ast.CXProgram) *stringpool.StringPool {
	state := runStateOf(prgrm)
	state.CxfxCallPool.StringPoolReset()
	return &state.CxfxCallPool
}
