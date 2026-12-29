//go:build cxfx

package graphics

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// The GL enums cxglPixelBytesCount reads, from
// https://registry.khronos.org/OpenGL/api/GL/glcorearb.h.
const (
	cxglPixelFormatRed         = 0x1903
	cxglPixelFormatRedInteger  = 0x8D94
	cxglPixelFormatRG          = 0x8227
	cxglPixelFormatRGInteger   = 0x8228
	cxglPixelFormatRGB         = 0x1907
	cxglPixelFormatRGBInteger  = 0x8D98
	cxglPixelKindByte          = 0x1400
	cxglPixelKindUnsignedByte  = 0x1401
	cxglPixelKindShort         = 0x1402
	cxglPixelKindUnsignedShort = 0x1403
	cxglPixelKindHalfFloat     = 0x140B
)

// OpGlGetExtension is gl.GetExtension(name str) bool, true when the GL has
// the extension. In the browser it also enables it, as getExtension of
// WebGL does.
func OpGlGetExtension(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, cxglGetExtension(ast.ProgramStringBytesRead(prgrm, &inputs[0])))
}

// cxglPixelBytesCount is the count of bytes glReadPixels writes for a
// width by height rectangle, with rows aligned to GL_PACK_ALIGNMENT 4.
func cxglPixelBytesCount(width, height int32, format, kind uint32) int {
	if width <= 0 || height <= 0 {
		return 0
	}
	components := 4
	switch format {
	case cxglPixelFormatRed, cxglPixelFormatRedInteger:
		components = 1
	case cxglPixelFormatRG, cxglPixelFormatRGInteger:
		components = 2
	case cxglPixelFormatRGB, cxglPixelFormatRGBInteger:
		components = 3
	}
	componentBytes := 4
	switch kind {
	case cxglPixelKindByte, cxglPixelKindUnsignedByte:
		componentBytes = 1
	case cxglPixelKindShort, cxglPixelKindUnsignedShort, cxglPixelKindHalfFloat:
		componentBytes = 2
	}
	rowBytes := int(width) * components * componentBytes
	return (rowBytes+3)/4*4*(int(height)-1) + rowBytes
}

// OpGlReadPixels is gl.ReadPixels(x, y, width, height, format, kind,
// pixels), glReadPixels into a slice the program made, []ui8 for
// UNSIGNED_BYTE or []f32 for FLOAT. A slice too short for the rectangle is
// a runtime error instead of a write past its end.
func OpGlReadPixels(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	width, height := inputs[2].I32Get(prgrm), inputs[3].I32Get(prgrm)
	format, kind := uint32(inputs[4].I32Get(prgrm)), uint32(inputs[5].I32Get(prgrm))
	pixels := inputs[6].SliceBytesGet(prgrm)
	if width < 0 || height < 0 || len(pixels) < cxglPixelBytesCount(width, height, format, kind) {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeSliceIndexOutOfRange)
		return
	}
	cxglReadPixels(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), width, height, format, kind, pixels)
}

// OpGlBufferBytesRead is gl.GetBufferSubData(target, offset, data), which
// fills data with the bytes of the buffer bound to target from offset, as
// many as data holds.
func OpGlBufferBytesRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	bufferBytes := inputs[2].SliceBytesGet(prgrm)
	if len(bufferBytes) == 0 {
		return
	}
	cxglBufferBytesRead(uint32(inputs[0].I32Get(prgrm)), int(inputs[1].I32Get(prgrm)), bufferBytes)
}

// OpGlTransformFeedbackVaryings is gl.TransformFeedbackVaryings(program,
// varyings, bufferMode), with the names of the varyings as a []str.
// VIOLATION STRHOT-512: B, GL takes the names as C or JavaScript strings, copied from program memory, #412.
func OpGlTransformFeedbackVaryings(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	slice := inputs[1].PtrGet(prgrm)
	count := len(ast.SliceElementsGet(prgrm, slice, valuetypes.PointerSizeBytes)) / int(valuetypes.PointerSizeBytes)
	varyings := make([]string, count)
	for index := range varyings {
		// A []str holds the address of each str object, as os.Args does.
		element := ast.CXValue{Offset: slice + valuetypes.ObjectHeaderSizeBytes + opcodetable.SliceHeaderSizeBytes + valuetypes.IntToPtrCast(index)*valuetypes.PointerSizeBytes}
		varyings[index] = string(element.StrBytesGet(prgrm))
	}
	cxglTransformFeedbackVaryings(uint32(inputs[0].I32Get(prgrm)), varyings, uint32(inputs[2].I32Get(prgrm)))
}

// transformFeedbackCountSupported is false, and raises a runtime error, for
// a count of objects other than 1, which the other Gen and Delete calls of
// sys/gl do not make either.
func transformFeedbackCountSupported(prgrm *ast.CXProgram, count int32) bool {
	if count != 1 {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeNotImplemented)
		return false
	}
	return true
}

// OpGlGenTransformFeedbacks is gl.GenTransformFeedbacks(1, id) i32.
func OpGlGenTransformFeedbacks(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	count := inputs[0].I32Get(prgrm)
	if !transformFeedbackCountSupported(prgrm, count) {
		return
	}
	transformFeedbackName := uint32(inputs[1].I32Get(prgrm))
	cxglGenTransformFeedbacks(count, &transformFeedbackName)
	outputs[0].I32Set(prgrm, int32(transformFeedbackName))
}

// OpGlDeleteTransformFeedbacks is gl.DeleteTransformFeedbacks(1, id).
func OpGlDeleteTransformFeedbacks(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	count := inputs[0].I32Get(prgrm)
	if !transformFeedbackCountSupported(prgrm, count) {
		return
	}
	transformFeedbackName := uint32(inputs[1].I32Get(prgrm))
	cxglDeleteTransformFeedbacks(count, &transformFeedbackName)
}
