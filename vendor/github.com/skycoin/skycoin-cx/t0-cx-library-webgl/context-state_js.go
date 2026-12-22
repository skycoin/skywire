package webgl

import (
	"syscall/js"
)

// ContextState is the WebGL context of the program and the OpenGL state that
// WebGL does not keep: the names, the matrix stacks and the vertices
// between Begin and End.
type ContextState struct {
	WebglContext js.Value

	WebglPrograms           NameTable
	WebglShaders            NameTable
	WebglBuffers            NameTable
	WebglTextures           NameTable
	WebglVertexArrays       NameTable
	WebglFramebuffers       NameTable
	WebglRenderbuffers      NameTable
	WebglTransformFeedbacks NameTable

	// WebglShaderKinds is the kind of each shader name, VERTEX_SHADER or
	// FRAGMENT_SHADER.
	WebglShaderKinds map[uint32]uint32
	// WebglProgramsLinked holds the program names that linked, so UseProgram
	// of a program without shaders leaves the fixed pipeline, as in OpenGL.
	WebglProgramsLinked map[uint32]bool
	// WebglProgramModelViewLocations and WebglProgramProjectionLocations are
	// the uniforms a #version 1xx shader reads for gl_ModelViewMatrix and
	// gl_ProjectionMatrix, by program name.
	WebglProgramModelViewLocations  map[uint32]js.Value
	WebglProgramProjectionLocations map[uint32]js.Value

	// WebglUniformLocations are the uniform locations GetUniformLocation
	// returned, by the int32 it returned, and WebglUniformLocationIndexes
	// the int32 of each program and name.
	WebglUniformLocations       []js.Value
	WebglUniformLocationIndexes map[string]int32

	WebglProgramCurrent     uint32
	WebglVertexArrayCurrent uint32
	WebglArrayBufferCurrent uint32
	WebglTextureCurrent     uint32
	// WebglTextureSizes is the width and height of level 0 of each texture.
	WebglTextureSizes map[uint32][2]int32
	WebglErrorPending uint32

	WebglMatrixMode      uint32
	WebglModelViewStack  []MatrixColumnMajor
	WebglProjectionStack []MatrixColumnMajor
	WebglTextureStack    []MatrixColumnMajor

	WebglColor                  [4]float32
	WebglTextureCoordinate      [2]float32
	WebglTexture2DEnabled       bool
	WebglTextureEnvironmentMode int32
	WebglPrimitive              uint32
	// WebglVertices holds the vertices since Begin, immediateVertexFloats
	// floats each: position, color and texture coordinate.
	WebglVertices []float32

	WebglImmediateProgram             js.Value
	WebglImmediateMatrixLocation      js.Value
	WebglImmediateTextureModeLocation js.Value
	WebglImmediateSamplerLocation     js.Value
	WebglImmediateBuffer              js.Value
	WebglImmediateVertexArray         js.Value
	WebglStagingBytes                 js.Value
	WebglStagingFloats                js.Value
	WebglStagingCapacityBytes         int
	WebglStagingPacked                []byte
	WebglImmediateTriangles           []float32
}

// VIOLATION: state outside a value passed in. Owner: t0-cx-library-webgl; a
// page has one current GL context, as a desktop process has.
var webglState ContextState
