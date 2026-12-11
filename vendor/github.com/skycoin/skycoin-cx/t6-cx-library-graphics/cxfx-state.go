//go:build cxfx

package graphics

import (
	"fmt"
	"image/gif"

	"github.com/go-gl/glfw/v3.3/glfw"
	"github.com/skycoin/gltext"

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

// VIOLATION: state outside State. Owner: t6-cx-library-graphics; GLFW and GL are per process, see D45.
var cxfxState State

// cxfxTableIndexAssertFailure ends the program for an index out of its table's
// range or naming a freed or never created slot.
// STRHOT REPORTER: builds the assert text of a bad index from the integers, #412.
func cxfxTableIndexAssertFailure(kind CxfxTableKind, tableIndex int32) {
	var names = [...]string{"window", "font", "texture pixels", "gif", "callback"}
	assert.PreconditionTrue(false, assert.ViolationText(fmt.Sprintf("cxfx %s handle %d is out of range, freed or never created", names[kind], tableIndex)))
}

// cxfxTableFullAssertFailure ends the program when a table has no free slot.
// STRHOT REPORTER: builds the assert text of a full table from the integers, #412.
func cxfxTableFullAssertFailure(kind CxfxTableKind, count int) {
	var names = [...]string{"window", "font", "texture pixels", "gif", "callback"}
	assert.PreconditionTrue(false, assert.ViolationText(fmt.Sprintf("cxfx %s table is full, it holds %d", names[kind], count)))
}

func cxfxWindowGet(windowIndex int32) *glfw.Window {
	if uint32(windowIndex) >= WindowCountMax || cxfxState.CxfxWindowTable[windowIndex] == nil {
		cxfxTableIndexAssertFailure(CxfxTableKindWindow, windowIndex)
	}
	return cxfxState.CxfxWindowTable[windowIndex]
}

func cxfxWindowAdd(window *glfw.Window) int32 {
	for windowIndex := range cxfxState.CxfxWindowTable {
		if cxfxState.CxfxWindowTable[windowIndex] == nil {
			cxfxState.CxfxWindowTable[windowIndex] = window
			return int32(windowIndex)
		}
	}
	cxfxTableFullAssertFailure(CxfxTableKindWindow, WindowCountMax)
	return -1
}

func cxfxFontGet(fontIndex int32) *gltext.Font {
	if uint32(fontIndex) >= FontCountMax || cxfxState.CxfxFontTable[fontIndex] == nil {
		cxfxTableIndexAssertFailure(CxfxTableKindFont, fontIndex)
	}
	return cxfxState.CxfxFontTable[fontIndex]
}

func cxfxFontAdd(font *gltext.Font) int32 {
	for fontIndex := range cxfxState.CxfxFontTable {
		if cxfxState.CxfxFontTable[fontIndex] == nil {
			cxfxState.CxfxFontTable[fontIndex] = font
			return int32(fontIndex)
		}
	}
	cxfxTableFullAssertFailure(CxfxTableKindFont, FontCountMax)
	return -1
}

func cxfxTexturePixelsGet(texturePixelsIndex int32) *TexturePixels {
	if uint32(texturePixelsIndex) >= TexturePixelsCountMax || cxfxState.CxfxTexturePixelsTable[texturePixelsIndex].TexturePixelsValues == nil {
		cxfxTableIndexAssertFailure(CxfxTableKindTexturePixels, texturePixelsIndex)
	}
	return &cxfxState.CxfxTexturePixelsTable[texturePixelsIndex]
}

func cxfxTexturePixelsAdd(pixels TexturePixels) int32 {
	for texturePixelsIndex := range cxfxState.CxfxTexturePixelsTable {
		if cxfxState.CxfxTexturePixelsTable[texturePixelsIndex].TexturePixelsValues == nil {
			cxfxState.CxfxTexturePixelsTable[texturePixelsIndex] = pixels
			return int32(texturePixelsIndex)
		}
	}
	cxfxTableFullAssertFailure(CxfxTableKindTexturePixels, TexturePixelsCountMax)
	return -1
}

func cxfxGifGet(gifIndex int32) *gif.GIF {
	if uint32(gifIndex) >= GifCountMax || cxfxState.CxfxGifTable[gifIndex] == nil {
		cxfxTableIndexAssertFailure(CxfxTableKindGif, gifIndex)
	}
	return cxfxState.CxfxGifTable[gifIndex]
}

func cxfxGifAdd(animation *gif.GIF) int32 {
	for gifIndex := range cxfxState.CxfxGifTable {
		if cxfxState.CxfxGifTable[gifIndex] == nil {
			cxfxState.CxfxGifTable[gifIndex] = animation
			return int32(gifIndex)
		}
	}
	cxfxTableFullAssertFailure(CxfxTableKindGif, GifCountMax)
	return -1
}

func cxfxCallbackI32I32Get(callbackIndex int32) ast.CXFunctionGid {
	if uint32(callbackIndex) >= uint32(cxfxState.CxfxCallbackI32I32Count) {
		cxfxTableIndexAssertFailure(CxfxTableKindCallbackI32I32, callbackIndex)
	}
	return cxfxState.CxfxCallbackI32I32Table[callbackIndex]
}

func cxfxCallbackI32I32Add(function ast.CXFunctionGid) int32 {
	callbackIndex := cxfxState.CxfxCallbackI32I32Count
	if callbackIndex >= CallbackI32I32CountMax {
		cxfxTableFullAssertFailure(CxfxTableKindCallbackI32I32, CallbackI32I32CountMax)
	}
	cxfxState.CxfxCallbackI32I32Table[callbackIndex] = function
	cxfxState.CxfxCallbackI32I32Count++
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
func cxfxCallbackInputsI32(index int, inputValue int32) {
	valuetypes.I32Write(cxfxState.CxfxCallbackInputBytes[index][:], 0, inputValue)
	cxfxState.CxfxCallbackInputs[index] = cxfxState.CxfxCallbackInputBytes[index][:4]
}

// cxfxCallbackInputsI64 writes inputValue as input index of an event callback.
func cxfxCallbackInputsI64(index int, inputValue int64) {
	valuetypes.I64Write(cxfxState.CxfxCallbackInputBytes[index][:], 0, inputValue)
	cxfxState.CxfxCallbackInputs[index] = cxfxState.CxfxCallbackInputBytes[index][:8]
}

// cxfxCallbackInputsF64 writes inputValue as input index of an event callback.
func cxfxCallbackInputsF64(index int, inputValue float64) {
	valuetypes.F64Write(cxfxState.CxfxCallbackInputBytes[index][:], 0, inputValue)
	cxfxState.CxfxCallbackInputs[index] = cxfxState.CxfxCallbackInputBytes[index][:8]
}

// cxfxCallPoolReset empties the call pool for a new opcode call and returns
// it.
func cxfxCallPoolReset() *stringpool.StringPool {
	cxfxState.CxfxCallPool.StringPoolReset()
	return &cxfxState.CxfxCallPool
}
