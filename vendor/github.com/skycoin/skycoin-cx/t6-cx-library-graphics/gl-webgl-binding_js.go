//go:build cxfx

package graphics

import (
	"encoding/binary"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	gl "github.com/skycoin/skycoin-cx/t0-cx-library-webgl"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// The values of the GL enums the opcodes of this package name, from
// https://registry.khronos.org/OpenGL/api/GL/glcorearb.h.
const (
	cxglClampToEdge                = 0x812F
	cxglNearest                    = 0x2600
	cxglRGB                        = 0x1907
	cxglRGBA                       = 0x1908
	cxglRGBA8                      = 0x8058
	cxglRGB16F                     = 0x881B
	cxglTexture2D                  = 0x0DE1
	cxglTextureCubeMap             = 0x8513
	cxglTextureCubeMapPositiveX    = 0x8515
	cxglTextureMagnificationFilter = 0x2800
	cxglTextureMinificationFilter  = 0x2801
	cxglTextureWrapR               = 0x8072
	cxglTextureWrapS               = 0x2802
	cxglTextureWrapT               = 0x2803
	cxglUnsignedByte               = 0x1401
	cxglFloat                      = 0x1406
	cxglTextureWidth               = 0x1000
	cxglTextureHeight              = 0x1001
)

// OpGlInit takes the WebGL2 context of the current window.
func OpGlInit(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if err := gl.Init(); err != nil {
		panic(err.Error())
	}
}

// cxglOneObjectRequire ends a program that makes or deletes more than one GL
// object in a call, which the desktop build does not do either.
func cxglOneObjectRequire(n int32) {
	if n > 1 {
		panic(valuetypes.CXRuntimeNotImplemented)
	}
}

func cxglTexParameteri(target uint32, pname uint32, param int32) {
	gl.TexParameteri(target, pname, param)
}

func cxglTexImage2D(target uint32, level int32, internalFormat int32, width int32, height int32, border int32, format uint32, gltype uint32, pixels []uint8) {
	gl.TexImage2D(target, level, internalFormat, width, height, border, format, gltype, pixels)
}

func cxglEnable(cap uint32) {
	gl.Enable(cap)
}

// cxglGetTexLevelParameteriv answers TEXTURE_WIDTH and TEXTURE_HEIGHT of
// the bound texture, which WebGL2 does not query.
func cxglGetTexLevelParameteriv(target uint32, level int32, pname uint32, params *int32) {
	width, height := gl.TextureSize()
	switch pname {
	case cxglTextureWidth:
		*params = width
	case cxglTextureHeight:
		*params = height
	}
}

func cxglBindTexture(target uint32, texture uint32) {
	gl.BindTexture(target, texture)
}

func cxglDeleteTextures(n int32, textures *uint32) {
	cxglOneObjectRequire(n)
	gl.DeleteTextures(*textures)
}

func cxglGenTextures(n int32, textures *uint32) {
	cxglOneObjectRequire(n)
	*textures = gl.GenTextures()
}

func cxglDeleteBuffers(n int32, buffers *uint32) {
	cxglOneObjectRequire(n)
	gl.DeleteBuffers(*buffers)
}

func cxglGenBuffers(n int32, buffers *uint32) {
	cxglOneObjectRequire(n)
	*buffers = gl.GenBuffers()
}

func cxglBufferData(target uint32, sizeBytes int, buffer []uint8, usage uint32) {
	gl.BufferData(target, sizeBytes, buffer, usage)
}

func cxglBufferSubData(target uint32, offset int, sizeBytes int, buffer []uint8) {
	gl.BufferSubData(target, offset, sizeBytes, buffer)
}

func cxglVertexAttribDivisor(index, divisor uint32) {
	gl.VertexAttribDivisor(index, divisor)
}

// cxglDrawBuffers reads the bufferCount uint32 enums packed in bufs.
func cxglDrawBuffers(bufferCount int32, bufs []uint8) {
	buffers := make([]uint32, 0, bufferCount)
	for index := 0; index < int(bufferCount) && index*4+4 <= len(bufs); index++ {
		buffers = append(buffers, binary.LittleEndian.Uint32(bufs[index*4:]))
	}
	gl.DrawBuffers(buffers)
}

func cxglBindAttribLocation(program uint32, index uint32, attributeName []byte) {
	gl.BindAttribLocation(program, index, string(attributeName))
}

func cxglGetAttribLocation(program uint32, attributeName []byte) int32 {
	return gl.GetAttribLocation(program, string(attributeName))
}

func cxglGetProgramiv(program uint32, pname uint32) int32 {
	return gl.GetProgramiv(program, pname)
}

// cxglLogText copies log, at most logSizeMaxBytes bytes, into the text
// scratch, as the desktop build returns it.
func cxglLogText(log string, logSizeMaxBytes int32) []byte {
	sizeBytes := min(len(log), int(max(logSizeMaxBytes, 0)))
	buffer := cxfxTextBufferEnsure(sizeBytes + 1)
	copy(buffer, log[:sizeBytes])
	return buffer[:sizeBytes]
}

func cxglGetProgramInfoLog(program uint32, logSizeMaxBytes int32) []byte {
	return cxglLogText(gl.GetProgramInfoLog(program), logSizeMaxBytes)
}

func cxglGetShaderiv(shader uint32, pname uint32) int32 {
	return gl.GetShaderiv(shader, pname)
}

func cxglGetShaderInfoLog(shader uint32, logSizeMaxBytes int32) []byte {
	return cxglLogText(gl.GetShaderInfoLog(shader), logSizeMaxBytes)
}

func cxglGetUniformLocation(program uint32, uniformName []byte) int32 {
	return gl.GetUniformLocation(program, string(uniformName))
}

func cxglShaderSource(shader uint32, count int32, source []byte) {
	cxglOneObjectRequire(count)
	gl.ShaderSource(shader, string(source))
}

func cxglUniform1fv(location int32, count int32, uniformValueBytes []uint8) {
	gl.UniformFloats(1, location, count, uniformValueBytes)
}

func cxglUniform2fv(location int32, count int32, uniformValueBytes []uint8) {
	gl.UniformFloats(2, location, count, uniformValueBytes)
}

func cxglUniform3fv(location int32, count int32, uniformValueBytes []uint8) {
	gl.UniformFloats(3, location, count, uniformValueBytes)
}

func cxglUniform4fv(location int32, count int32, uniformValueBytes []uint8) {
	gl.UniformFloats(4, location, count, uniformValueBytes)
}

func cxglUniform1iv(location int32, count int32, uniformValueBytes []uint8) {
	gl.UniformIntegers(1, location, count, uniformValueBytes)
}

func cxglUniform2iv(location int32, count int32, uniformValueBytes []uint8) {
	gl.UniformIntegers(2, location, count, uniformValueBytes)
}

func cxglUniform3iv(location int32, count int32, uniformValueBytes []uint8) {
	gl.UniformIntegers(3, location, count, uniformValueBytes)
}

func cxglUniform4iv(location int32, count int32, uniformValueBytes []uint8) {
	gl.UniformIntegers(4, location, count, uniformValueBytes)
}

func cxglUniformMatrix2fv(location int32, count int32, transpose bool, uniformValueBytes []uint8) {
	gl.UniformMatrices(2, location, count, transpose, uniformValueBytes)
}

func cxglUniformMatrix3fv(location int32, count int32, transpose bool, uniformValueBytes []uint8) {
	gl.UniformMatrices(3, location, count, transpose, uniformValueBytes)
}

func cxglUniformMatrix4fv(location int32, count int32, transpose bool, uniformValueBytes []uint8) {
	gl.UniformMatrices(4, location, count, transpose, uniformValueBytes)
}

func cxglClearBufferiv(buffer uint32, drawBuffer int32, clearValues []int32) {
	gl.BufferClearIntegers(buffer, drawBuffer, clearValues)
}

func cxglClearBufferuiv(buffer uint32, drawBuffer int32, clearValues []uint32) {
	gl.BufferClearUnsignedIntegers(buffer, drawBuffer, clearValues)
}

func cxglClearBufferfv(buffer uint32, drawBuffer int32, clearValues []float32) {
	gl.BufferClearFloats(buffer, drawBuffer, clearValues)
}

func cxglDeleteRenderbuffers(n int32, renderbuffers *uint32) {
	cxglOneObjectRequire(n)
	gl.DeleteRenderbuffers(*renderbuffers)
}

func cxglGenRenderbuffers(n int32, renderbuffers *uint32) {
	cxglOneObjectRequire(n)
	*renderbuffers = gl.GenRenderbuffers()
}

func cxglDeleteFramebuffers(n int32, framebuffers *uint32) {
	cxglOneObjectRequire(n)
	gl.DeleteFramebuffers(*framebuffers)
}

func cxglGenFramebuffers(n int32, framebuffers *uint32) {
	cxglOneObjectRequire(n)
	*framebuffers = gl.GenFramebuffers()
}

func cxglBindVertexArrayAPPLE(array uint32) {
	gl.BindVertexArray(array)
}

func cxglBindVertexArray(array uint32) {
	gl.BindVertexArray(array)
}

func cxglDeleteVertexArraysAPPLE(n int32, arrays *uint32) {
	cxglOneObjectRequire(n)
	gl.DeleteVertexArrays(*arrays)
}

func cxglDeleteVertexArrays(n int32, arrays *uint32) {
	cxglOneObjectRequire(n)
	gl.DeleteVertexArrays(*arrays)
}

func cxglGenVertexArraysAPPLE(n int32, arrays *uint32) {
	cxglOneObjectRequire(n)
	*arrays = gl.GenVertexArrays()
}

func cxglGenVertexArrays(n int32, arrays *uint32) {
	cxglOneObjectRequire(n)
	*arrays = gl.GenVertexArrays()
}

// OpGlLightfv ends the program, as on the desktop: the fixed pipeline has
// no lighting.
func OpGlLightfv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	panic("gl.Lightfv")
}

func cxglGetExtension(extensionNameBytes []byte) bool {
	return gl.ExtensionEnable(string(extensionNameBytes))
}

func cxglReadPixels(x, y, width, height int32, format, kind uint32, pixels []uint8) {
	gl.PixelsRead(x, y, width, height, format, kind, pixels)
}

func cxglBufferBytesRead(target uint32, offset int, bufferBytes []uint8) {
	gl.BufferBytesRead(target, offset, bufferBytes)
}

func cxglTransformFeedbackVaryings(program uint32, varyings []string, bufferMode uint32) {
	gl.TransformFeedbackVaryings(program, varyings, bufferMode)
}

func cxglGenTransformFeedbacks(n int32, transformFeedbackNames *uint32) {
	*transformFeedbackNames = gl.TransformFeedbackCreate()
}

func cxglDeleteTransformFeedbacks(n int32, transformFeedbackNames *uint32) {
	gl.TransformFeedbackDelete(*transformFeedbackNames)
}
