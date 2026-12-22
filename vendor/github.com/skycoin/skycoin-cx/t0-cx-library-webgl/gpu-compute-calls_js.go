package webgl

import (
	"syscall/js"
)

// extensionColorBufferFloat is the WebGL2 extension that makes RGBA32F,
// RGBA16F and the other float formats renderable, which Init enables.
const extensionColorBufferFloat = "EXT_color_buffer_float"

// pixelArrayConstructors names the typed array readPixels of WebGL2 takes
// for each pixel kind. Every other kind, UNSIGNED_BYTE among them, takes a
// Uint8Array.
var pixelArrayConstructors = map[uint32]struct {
	constructorName  string
	elementSizeBytes int
}{
	0x1400: {"Int8Array", 1},    // BYTE
	0x1402: {"Int16Array", 2},   // SHORT
	0x1403: {"Uint16Array", 2},  // UNSIGNED_SHORT
	0x1404: {"Int32Array", 4},   // INT
	0x1405: {"Uint32Array", 4},  // UNSIGNED_INT
	0x1406: {"Float32Array", 4}, // FLOAT
	0x140B: {"Uint16Array", 2},  // HALF_FLOAT
}

// ExtensionEnable is getExtension of WebGL: it enables the extension and is
// true when the browser has it.
func ExtensionEnable(extensionName string) bool {
	return contextCall("getExtension", extensionName).Truthy()
}

// PixelsRead is glReadPixels into pixels, the bytes of a slice of the
// element type of kind, such as float32 for FLOAT.
func PixelsRead(x, y, width, height int32, format, kind uint32, pixels []byte) {
	staging := stagingBytesEnsure(len(pixels))
	view := staging
	if constructor, found := pixelArrayConstructors[kind]; found {
		view = js.Global().Get(constructor.constructorName).New(staging.Get("buffer"), 0, len(pixels)/constructor.elementSizeBytes)
	}
	contextCall("readPixels", x, y, width, height, format, kind, view)
	js.CopyBytesToGo(pixels, staging)
}

// BufferBytesRead is glGetBufferSubData of len(bufferBytes) bytes from offset of
// the buffer bound to target.
func BufferBytesRead(target uint32, offset int, bufferBytes []byte) {
	staging := stagingBytesEnsure(len(bufferBytes))
	contextCall("getBufferSubData", target, offset, staging, 0, len(bufferBytes))
	js.CopyBytesToGo(bufferBytes, staging)
}

// TransformFeedbackVaryings is glTransformFeedbackVaryings, called before
// LinkProgram.
func TransformFeedbackVaryings(program uint32, varyings []string, bufferMode uint32) {
	names := make([]any, len(varyings))
	for index, varying := range varyings {
		names[index] = varying
	}
	contextCall("transformFeedbackVaryings", webglState.WebglPrograms.NameTableObject(program), names, bufferMode)
}

// BindBufferBase is glBindBufferBase.
func BindBufferBase(target, index, buffer uint32) {
	contextCall("bindBufferBase", target, index, webglState.WebglBuffers.NameTableObject(buffer))
}

// BeginTransformFeedback is glBeginTransformFeedback.
func BeginTransformFeedback(primitiveMode uint32) {
	contextCall("beginTransformFeedback", primitiveMode)
}

// EndTransformFeedback is glEndTransformFeedback.
func EndTransformFeedback() { contextCall("endTransformFeedback") }

// TransformFeedbackCreate is glGenTransformFeedbacks of one transform
// feedback object.
func TransformFeedbackCreate() uint32 {
	return webglState.WebglTransformFeedbacks.NameTableAdd(contextCall("createTransformFeedback"))
}

// TransformFeedbackDelete is glDeleteTransformFeedbacks of one transform
// feedback object.
func TransformFeedbackDelete(transformFeedback uint32) {
	contextCall("deleteTransformFeedback", webglState.WebglTransformFeedbacks.NameTableRemove(transformFeedback))
}

// BindTransformFeedback is glBindTransformFeedback.
func BindTransformFeedback(target, transformFeedback uint32) {
	contextCall("bindTransformFeedback", target, webglState.WebglTransformFeedbacks.NameTableObject(transformFeedback))
}
