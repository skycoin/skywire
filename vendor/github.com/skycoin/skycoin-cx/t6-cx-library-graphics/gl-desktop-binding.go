//go:build cxfx && !js

package graphics

import (
	"github.com/go-gl/gl/v3.2-compatibility/gl"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

const (
	cxglClampToEdge                = gl.CLAMP_TO_EDGE
	cxglNearest                    = gl.NEAREST
	cxglRGB                        = gl.RGB
	cxglRGBA                       = gl.RGBA
	cxglRGBA8                      = gl.RGBA8
	cxglRGB16F                     = gl.RGB16F
	cxglTexture2D                  = gl.TEXTURE_2D
	cxglTextureCubeMap             = gl.TEXTURE_CUBE_MAP
	cxglTextureCubeMapPositiveX    = gl.TEXTURE_CUBE_MAP_POSITIVE_X
	cxglTextureMagnificationFilter = gl.TEXTURE_MAG_FILTER
	cxglTextureMinificationFilter  = gl.TEXTURE_MIN_FILTER
	cxglTextureWrapR               = gl.TEXTURE_WRAP_R
	cxglTextureWrapS               = gl.TEXTURE_WRAP_S
	cxglTextureWrapT               = gl.TEXTURE_WRAP_T
	cxglUnsignedByte               = gl.UNSIGNED_BYTE
	cxglFloat                      = gl.FLOAT
)

// gogl
func OpGlInit(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	gl.Init()
}

// cxgl_1_0
func cxglTexParameteri(target uint32, pname uint32, param int32) {
	gl.TexParameteri(target, pname, param)
}

func cxglTexImage2D(target uint32, level int32, internalFormat int32, width int32, height int32, border int32, format uint32, gltype uint32, pixels []uint8) {
	gl.TexImage2D(target, level, internalFormat, width, height, border, format, gltype, SliceUI8ToPtr(pixels))
}

func cxglEnable(cap uint32) {
	gl.Enable(cap)
}

func cxglGetTexLevelParameteriv(target uint32, level int32, pname uint32, params *int32) {
	gl.GetTexLevelParameteriv(target, level, pname, params)
}

// cxgl_1_1
func cxglBindTexture(target uint32, texture uint32) {
	gl.BindTexture(target, texture)
}

func cxglDeleteTextures(n int32, textures *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.DeleteTextures(n, textures)
}

func cxglGenTextures(n int32, textures *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.GenTextures(n, textures)
}

// cxgl_1_5
func cxglDeleteBuffers(n int32, buffers *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.DeleteBuffers(n, buffers)
}

func cxglGenBuffers(n int32, buffers *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.GenBuffers(n, buffers)
}

// cxgl_2_0
func cxglBufferData(target uint32, sizeBytes int, buffer []uint8, usage uint32) {
	gl.BufferData(target, sizeBytes, SliceUI8ToPtr(buffer), usage)
}

func cxglBufferSubData(target uint32, offset int, sizeBytes int, buffer []uint8) {
	gl.BufferSubData(target, offset, sizeBytes, SliceUI8ToPtr(buffer))
}

// cxglVertexAttribDivisor is glVertexAttribDivisor of OpenGL 3.3, which the
// 3.2 compatibility profile has as ARB_instanced_arrays.
func cxglVertexAttribDivisor(index, divisor uint32) {
	gl.VertexAttribDivisorARB(index, divisor)
}

func cxglDrawBuffers(bufferCount int32, bufs []uint8) {
	gl.DrawBuffers(bufferCount, (*uint32)(SliceUI8ToPtr(bufs)))
}

func cxglBindAttribLocation(program uint32, index uint32, attributeName []byte) {
	gl.BindAttribLocation(program, index, cxfxTextNulTerminated(attributeName))
}

func cxglGetAttribLocation(program uint32, attributeName []byte) int32 {
	return gl.GetAttribLocation(program, cxfxTextNulTerminated(attributeName))
}

func cxglGetProgramiv(program uint32, pname uint32) int32 {
	var params int32
	gl.GetProgramiv(program, pname, &params)
	return params
}

// cxglGetProgramInfoLog returns the info log in the text scratch, valid until
// the next GL name or log is read.
func cxglGetProgramInfoLog(program uint32, logSizeMaxBytes int32) []byte {
	buffer := cxfxTextBufferEnsure(int(max(logSizeMaxBytes, 0)) + 1)
	var logSizeBytes int32
	gl.GetProgramInfoLog(program, max(logSizeMaxBytes, 0), &logSizeBytes, &buffer[0])
	return buffer[:logSizeBytes]
}

func cxglGetShaderiv(shader uint32, pname uint32) int32 {
	var params int32
	gl.GetShaderiv(shader, pname, &params)
	return params
}

// cxglGetShaderInfoLog returns the info log in the text scratch, valid until
// the next GL name or log is read.
func cxglGetShaderInfoLog(shader uint32, logSizeMaxBytes int32) []byte {
	buffer := cxfxTextBufferEnsure(int(max(logSizeMaxBytes, 0)) + 1)
	var logSizeBytes int32
	gl.GetShaderInfoLog(shader, max(logSizeMaxBytes, 0), &logSizeBytes, &buffer[0])
	return buffer[:logSizeBytes]
}

func cxglGetUniformLocation(program uint32, uniformName []byte) int32 {
	return gl.GetUniformLocation(program, cxfxTextNulTerminated(uniformName))
}

// cxglShaderSource hands GL the source where it is in program memory with its
// length, so it is not copied. The memory stays pinned while GL reads it.
// GCREACH: allocates the argument holder once, see docs/GarbageCollector.md.
func cxglShaderSource(shader uint32, count int32, source []byte) {
	if count > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	if cxfxState.CxfxShaderSource == nil {
		cxfxState.CxfxShaderSource = &ShaderSourceArgument{}
	}
	argument := cxfxState.CxfxShaderSource
	if len(source) == 0 {
		argument.CxfxShaderSourcePointer = cxfxTextNulTerminated(source)
	} else {
		argument.CxfxShaderSourcePointer = &source[0]
	}
	argument.CxfxShaderSourceSizeBytes = int32(len(source))
	cxfxState.CxfxShaderSourcePinner.Pin(argument.CxfxShaderSourcePointer)
	gl.ShaderSource(shader, count, &argument.CxfxShaderSourcePointer, &argument.CxfxShaderSourceSizeBytes)
	cxfxState.CxfxShaderSourcePinner.Unpin()
	argument.CxfxShaderSourcePointer = nil
}

func cxglUniform1fv(location int32, count int32, uniformValueBytes []uint8) {
	gl.Uniform1fv(location, count, (*float32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniform2fv(location int32, count int32, uniformValueBytes []uint8) {
	gl.Uniform2fv(location, count, (*float32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniform3fv(location int32, count int32, uniformValueBytes []uint8) {
	gl.Uniform3fv(location, count, (*float32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniform4fv(location int32, count int32, uniformValueBytes []uint8) {
	gl.Uniform4fv(location, count, (*float32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniform1iv(location int32, count int32, uniformValueBytes []uint8) {
	gl.Uniform1iv(location, count, (*int32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniform2iv(location int32, count int32, uniformValueBytes []uint8) {
	gl.Uniform2iv(location, count, (*int32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniform3iv(location int32, count int32, uniformValueBytes []uint8) {
	gl.Uniform3iv(location, count, (*int32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniform4iv(location int32, count int32, uniformValueBytes []uint8) {
	gl.Uniform4iv(location, count, (*int32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniformMatrix2fv(location int32, count int32, transpose bool, uniformValueBytes []uint8) {
	gl.UniformMatrix2fv(location, count, transpose, (*float32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniformMatrix3fv(location int32, count int32, transpose bool, uniformValueBytes []uint8) {
	gl.UniformMatrix3fv(location, count, transpose, (*float32)(SliceUI8ToPtr(uniformValueBytes)))
}

func cxglUniformMatrix4fv(location int32, count int32, transpose bool, uniformValueBytes []uint8) {
	gl.UniformMatrix4fv(location, count, transpose, (*float32)(SliceUI8ToPtr(uniformValueBytes)))
}

// cxgl_3_0
func cxglClearBufferiv(buffer uint32, drawBuffer int32, clearValues []int32) {
	gl.ClearBufferiv(buffer, drawBuffer, (*int32)(SliceI32ToPtr(clearValues)))
}

func cxglClearBufferuiv(buffer uint32, drawBuffer int32, clearValues []uint32) {
	gl.ClearBufferuiv(buffer, drawBuffer, (*uint32)(SliceUI32ToPtr(clearValues)))
}

func cxglClearBufferfv(buffer uint32, drawBuffer int32, clearValues []float32) {
	gl.ClearBufferfv(buffer, drawBuffer, (*float32)(SliceF32ToPtr(clearValues)))
}

func cxglDeleteRenderbuffers(n int32, renderbuffers *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.DeleteRenderbuffers(n, renderbuffers)
}

func cxglGenRenderbuffers(n int32, renderbuffers *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.GenRenderbuffers(n, renderbuffers)
}

func cxglDeleteFramebuffers(n int32, framebuffers *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.DeleteFramebuffers(n, framebuffers)
}

func cxglGenFramebuffers(n int32, framebuffers *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.GenFramebuffers(n, framebuffers)
}

func cxglBindVertexArrayAPPLE(array uint32) {
	gl.BindVertexArrayAPPLE(array)
}

func cxglBindVertexArray(array uint32) {
	gl.BindVertexArray(array)
}

func cxglDeleteVertexArraysAPPLE(n int32, arrays *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.DeleteVertexArraysAPPLE(n, arrays)
}

func cxglDeleteVertexArrays(n int32, arrays *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.DeleteVertexArrays(n, arrays)
}

func cxglGenVertexArraysAPPLE(n int32, arrays *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.GenVertexArraysAPPLE(n, arrays)
}

func cxglGenVertexArrays(n int32, arrays *uint32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
	gl.GenVertexArrays(n, arrays)
}

// gl_0_0
func OpGlLightfv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	// pointers
	panic("gl.Lightfv")
}

// cxglFloatExtensionsCore are the WebGL extensions whose features OpenGL
// 3.0 and later have in core, float color buffers, their blending and
// linear filtering of float textures, so the desktop answers yes to them.
var cxglFloatExtensionsCore = map[string]bool{
	"EXT_color_buffer_float":   true,
	"EXT_float_blend":          true,
	"OES_texture_float_linear": true,
}

// VIOLATION STRHOT-514: B, GL names its extensions in C strings, compared with the name the program gave, #412.
// cxglGetExtension is true for the WebGL names of features that are core
// in OpenGL 3.0, and for a name in GL_EXTENSIONS, with or without GL_.
func cxglGetExtension(extensionNameBytes []byte) bool {
	extensionName := string(extensionNameBytes)
	if cxglFloatExtensionsCore[extensionName] {
		return true
	}
	var count int32
	gl.GetIntegerv(gl.NUM_EXTENSIONS, &count)
	for index := int32(0); index < count; index++ {
		extension := gl.GoStr(gl.GetStringi(gl.EXTENSIONS, uint32(index)))
		if extension == extensionName || extension == "GL_"+extensionName {
			return true
		}
	}
	return false
}

func cxglReadPixels(x, y, width, height int32, format, kind uint32, pixels []uint8) {
	gl.ReadPixels(x, y, width, height, format, kind, SliceUI8ToPtr(pixels))
}

func cxglBufferBytesRead(target uint32, offset int, bufferBytes []uint8) {
	gl.GetBufferSubData(target, offset, len(bufferBytes), SliceUI8ToPtr(bufferBytes))
}

// VIOLATION STRHOT-513: B, glTransformFeedbackVaryings takes the names as NUL terminated C strings, #412.
func cxglTransformFeedbackVaryings(program uint32, varyings []string, bufferMode uint32) {
	if len(varyings) == 0 {
		gl.TransformFeedbackVaryings(program, 0, nil, bufferMode)
		return
	}
	terminated := make([]string, len(varyings))
	for index, varying := range varyings {
		terminated[index] = varying + "\x00"
	}
	names, free := gl.Strs(terminated...)
	defer free()
	gl.TransformFeedbackVaryings(program, int32(len(varyings)), names, bufferMode)
}

// cxglGenTransformFeedbacks is glGenTransformFeedbacks of OpenGL 4.0, which
// the 3.2 compatibility profile has as ARB_transform_feedback2.
func cxglGenTransformFeedbacks(n int32, transformFeedbackNames *uint32) {
	gl.GenTransformFeedbacks(n, transformFeedbackNames)
}

func cxglDeleteTransformFeedbacks(n int32, transformFeedbackNames *uint32) {
	gl.DeleteTransformFeedbacks(n, transformFeedbackNames)
}
