package webgl

import (
	"errors"
	"strconv"
	"strings"
	"syscall/js"
)

// ContextCurrentProperty is the property of globalThis where
// t0-cx-library-glfw puts the WebGL2 context of the window made current.
const ContextCurrentProperty = "cxfxContextCurrent"

// The capabilities glEnable passes to WebGL2. TEXTURE_2D is kept here for the
// fixed pipeline and the others, such as LINE_SMOOTH, have no WebGL form.
var enableCapabilities = map[uint32]bool{
	0x0BE2: true, // BLEND
	0x0B44: true, // CULL_FACE
	0x0B71: true, // DEPTH_TEST
	0x0BD0: true, // DITHER
	0x8037: true, // POLYGON_OFFSET_FILL
	0x809E: true, // SAMPLE_ALPHA_TO_COVERAGE
	0x80A0: true, // SAMPLE_COVERAGE
	0x0C11: true, // SCISSOR_TEST
	0x0B90: true, // STENCIL_TEST
	0x8C89: true, // RASTERIZER_DISCARD
}

// Init is gl.Init: it takes the context of the current window and sets up
// the fixed pipeline. It fails without a current WebGL2 context.
func Init() error {
	context := js.Global().Get(ContextCurrentProperty)
	if context.IsUndefined() || context.IsNull() {
		return errors.New("gl.Init: no WebGL2 context is current, call glfw.CreateWindow and glfw.MakeContextCurrent first")
	}
	webglState = ContextState{
		WebglContext:                    context,
		WebglShaderKinds:                map[uint32]uint32{},
		WebglProgramsLinked:             map[uint32]bool{},
		WebglProgramModelViewLocations:  map[uint32]js.Value{},
		WebglProgramProjectionLocations: map[uint32]js.Value{},
		WebglUniformLocationIndexes:     map[string]int32{},
		WebglTextureSizes:               map[uint32][2]int32{},
	}
	// Float color attachments are core in desktop OpenGL 3.0 and need this
	// extension in WebGL2, so a program renders to RGBA32F in both.
	contextCall("getExtension", extensionColorBufferFloat)
	return fixedPipelineInit()
}

func contextCall(method string, arguments ...any) js.Value {
	if webglState.WebglContext.IsUndefined() {
		return js.Undefined()
	}
	return webglState.WebglContext.Call(method, arguments...)
}

// Clear is glClear.
func Clear(mask uint32) { contextCall("clear", mask) }

// ClearColor is glClearColor.
func ClearColor(red, green, blue, alpha float32) { contextCall("clearColor", red, green, blue, alpha) }

// ClearDepth is glClearDepth.
func ClearDepth(depth float64) { contextCall("clearDepth", depth) }

// ClearStencil is glClearStencil.
func ClearStencil(stencil int32) { contextCall("clearStencil", stencil) }

// Viewport is glViewport.
func Viewport(x, y, width, height int32) { contextCall("viewport", x, y, width, height) }

// Scissor is glScissor.
func Scissor(x, y, width, height int32) { contextCall("scissor", x, y, width, height) }

// Enable is glEnable.
func Enable(capability uint32) {
	if capability == enumTexture2D {
		webglState.WebglTexture2DEnabled = true
	} else if enableCapabilities[capability] {
		contextCall("enable", capability)
	}
}

// Disable is glDisable.
func Disable(capability uint32) {
	if capability == enumTexture2D {
		webglState.WebglTexture2DEnabled = false
	} else if enableCapabilities[capability] {
		contextCall("disable", capability)
	}
}

// Hint is glHint, of which WebGL2 knows GENERATE_MIPMAP_HINT and
// FRAGMENT_SHADER_DERIVATIVE_HINT.
func Hint(target, mode uint32) {
	if target == 0x8192 || target == 0x8B8B {
		contextCall("hint", target, mode)
	}
}

// GetError is glGetError.
func GetError() uint32 {
	if pending := webglState.WebglErrorPending; pending != 0 {
		webglState.WebglErrorPending = 0
		return pending
	}
	return uint32(contextCall("getError").Int())
}

// BlendFunc is glBlendFunc.
func BlendFunc(source, destination uint32) { contextCall("blendFunc", source, destination) }

// BlendFuncSeparate is glBlendFuncSeparate.
func BlendFuncSeparate(sourceRGB, destinationRGB, sourceAlpha, destinationAlpha uint32) {
	contextCall("blendFuncSeparate", sourceRGB, destinationRGB, sourceAlpha, destinationAlpha)
}

// ColorMask is glColorMask.
func ColorMask(red, green, blue, alpha bool) { contextCall("colorMask", red, green, blue, alpha) }

// DepthFunc is glDepthFunc.
func DepthFunc(function uint32) { contextCall("depthFunc", function) }

// DepthMask is glDepthMask.
func DepthMask(flag bool) { contextCall("depthMask", flag) }

// DepthRange is glDepthRange.
func DepthRange(near, far float64) { contextCall("depthRange", near, far) }

// CullFace is glCullFace.
func CullFace(mode uint32) { contextCall("cullFace", mode) }

// FrontFace is glFrontFace.
func FrontFace(mode uint32) { contextCall("frontFace", mode) }

// StencilFunc is glStencilFunc.
func StencilFunc(function uint32, reference int32, mask uint32) {
	contextCall("stencilFunc", function, reference, mask)
}

// StencilFuncSeparate is glStencilFuncSeparate.
func StencilFuncSeparate(face, function uint32, reference int32, mask uint32) {
	contextCall("stencilFuncSeparate", face, function, reference, mask)
}

// StencilMask is glStencilMask.
func StencilMask(mask uint32) { contextCall("stencilMask", mask) }

// StencilMaskSeparate is glStencilMaskSeparate.
func StencilMaskSeparate(face, mask uint32) { contextCall("stencilMaskSeparate", face, mask) }

// StencilOp is glStencilOp.
func StencilOp(fail, depthFail, depthPass uint32) {
	contextCall("stencilOp", fail, depthFail, depthPass)
}

// StencilOpSeparate is glStencilOpSeparate.
func StencilOpSeparate(face, fail, depthFail, depthPass uint32) {
	contextCall("stencilOpSeparate", face, fail, depthFail, depthPass)
}

// CreateProgram is glCreateProgram.
func CreateProgram() uint32 {
	return webglState.WebglPrograms.NameTableAdd(contextCall("createProgram"))
}

// DeleteProgram is glDeleteProgram.
func DeleteProgram(program uint32) {
	contextCall("deleteProgram", webglState.WebglPrograms.NameTableRemove(program))
	delete(webglState.WebglProgramsLinked, program)
}

// CreateShader is glCreateShader.
func CreateShader(kind uint32) uint32 {
	shader := webglState.WebglShaders.NameTableAdd(contextCall("createShader", kind))
	webglState.WebglShaderKinds[shader] = kind
	return shader
}

// DeleteShader is glDeleteShader.
func DeleteShader(shader uint32) {
	contextCall("deleteShader", webglState.WebglShaders.NameTableRemove(shader))
}

// ShaderSource is glShaderSource of one string. The source is translated by
// ShaderSourceTranslate.
func ShaderSource(shader uint32, source string) {
	source = strings.TrimRight(source, "\x00")
	contextCall("shaderSource", webglState.WebglShaders.NameTableObject(shader), ShaderSourceTranslate(webglState.WebglShaderKinds[shader], source))
}

// CompileShader is glCompileShader.
func CompileShader(shader uint32) {
	contextCall("compileShader", webglState.WebglShaders.NameTableObject(shader))
}

// AttachShader is glAttachShader.
func AttachShader(program, shader uint32) {
	contextCall("attachShader", webglState.WebglPrograms.NameTableObject(program), webglState.WebglShaders.NameTableObject(shader))
}

// DetachShader is glDetachShader.
func DetachShader(program, shader uint32) {
	contextCall("detachShader", webglState.WebglPrograms.NameTableObject(program), webglState.WebglShaders.NameTableObject(shader))
}

// LinkProgram is glLinkProgram. Attribute 0 is the gl_Vertex of a #version
// 1xx shader, as in the compatibility profile.
func LinkProgram(program uint32) {
	webglObject := webglState.WebglPrograms.NameTableObject(program)
	if webglObject.IsNull() {
		return
	}
	shaders := contextCall("getAttachedShaders", webglObject)
	if shaders.IsNull() || shaders.Length() == 0 {
		// OpenGL fails the link of a program without shaders, and WebGL
		// would print a warning for it and for each UseProgram after.
		webglState.WebglProgramsLinked[program] = false
		return
	}
	contextCall("bindAttribLocation", webglObject, 0, shaderVertexAttributeName)
	contextCall("linkProgram", webglObject)
	linked := contextCall("getProgramParameter", webglObject, 0x8B82).Truthy()
	webglState.WebglProgramsLinked[program] = linked
	delete(webglState.WebglProgramModelViewLocations, program)
	delete(webglState.WebglProgramProjectionLocations, program)
	if !linked {
		return
	}
	if location := contextCall("getUniformLocation", webglObject, shaderModelViewUniformName); !location.IsNull() {
		webglState.WebglProgramModelViewLocations[program] = location
	}
	if location := contextCall("getUniformLocation", webglObject, shaderProjectionUniformName); !location.IsNull() {
		webglState.WebglProgramProjectionLocations[program] = location
	}
}

// UseProgram is glUseProgram. A program that did not link sets the error
// INVALID_OPERATION and leaves the current program, as in OpenGL.
func UseProgram(program uint32) {
	if program != 0 && !webglState.WebglProgramsLinked[program] {
		webglState.WebglErrorPending = enumInvalidOperation
		return
	}
	webglState.WebglProgramCurrent = program
	contextCall("useProgram", programCurrentObject())
}

// GetShaderiv is glGetShaderiv of one value.
func GetShaderiv(shader uint32, parameter uint32) int32 {
	webglObject := webglState.WebglShaders.NameTableObject(shader)
	if parameter == 0x8B84 { // INFO_LOG_LENGTH
		return int32(len(GetShaderInfoLog(shader)) + 1)
	}
	return valueInteger(contextCall("getShaderParameter", webglObject, parameter))
}

// GetShaderInfoLog is glGetShaderInfoLog.
func GetShaderInfoLog(shader uint32) string {
	log := contextCall("getShaderInfoLog", webglState.WebglShaders.NameTableObject(shader))
	if log.Type() != js.TypeString {
		return ""
	}
	return log.String()
}

// GetProgramiv is glGetProgramiv of one value.
func GetProgramiv(program uint32, parameter uint32) int32 {
	if parameter == 0x8B84 { // INFO_LOG_LENGTH
		return int32(len(GetProgramInfoLog(program)) + 1)
	}
	if parameter == 0x8B82 { // LINK_STATUS
		if webglState.WebglProgramsLinked[program] {
			return 1
		}
		return 0
	}
	return valueInteger(contextCall("getProgramParameter", webglState.WebglPrograms.NameTableObject(program), parameter))
}

// GetProgramInfoLog is glGetProgramInfoLog.
func GetProgramInfoLog(program uint32) string {
	webglObject := webglState.WebglPrograms.NameTableObject(program)
	if shaders := contextCall("getAttachedShaders", webglObject); shaders.Type() == js.TypeObject && shaders.Length() == 0 {
		return "the program has no shaders"
	}
	log := contextCall("getProgramInfoLog", webglObject)
	if log.Type() != js.TypeString {
		return ""
	}
	return log.String()
}

// valueInteger is a WebGL answer as the int32 of glGet: a boolean as 1 or 0.
func valueInteger(jsValue js.Value) int32 {
	switch jsValue.Type() {
	case js.TypeBoolean:
		if jsValue.Bool() {
			return 1
		}
	case js.TypeNumber:
		return int32(jsValue.Int())
	}
	return 0
}

// GetAttribLocation is glGetAttribLocation.
func GetAttribLocation(program uint32, attributeName string) int32 {
	return int32(contextCall("getAttribLocation", webglState.WebglPrograms.NameTableObject(program), attributeName).Int())
}

// BindAttribLocation is glBindAttribLocation.
func BindAttribLocation(program, index uint32, attributeName string) {
	contextCall("bindAttribLocation", webglState.WebglPrograms.NameTableObject(program), index, attributeName)
}

// GetUniformLocation is glGetUniformLocation. The int32 indexes the
// locations this package keeps, and -1 is a name the program does not use.
func GetUniformLocation(program uint32, uniformName string) int32 {
	key := strconv.FormatUint(uint64(program), 10) + " " + uniformName
	if index, found := webglState.WebglUniformLocationIndexes[key]; found {
		return index
	}
	location := contextCall("getUniformLocation", webglState.WebglPrograms.NameTableObject(program), uniformName)
	index := int32(-1)
	if location.Type() == js.TypeObject {
		webglState.WebglUniformLocations = append(webglState.WebglUniformLocations, location)
		index = int32(len(webglState.WebglUniformLocations) - 1)
	}
	webglState.WebglUniformLocationIndexes[key] = index
	return index
}

// uniformLocation returns the WebGL location of the int32 GetUniformLocation
// returned, and false for -1 or an unknown one.
func uniformLocation(location int32) (js.Value, bool) {
	if location < 0 || int(location) >= len(webglState.WebglUniformLocations) {
		return js.Null(), false
	}
	return webglState.WebglUniformLocations[location], true
}

// Uniform1f is glUniform1f.
func Uniform1f(location int32, v0 float32) {
	if webglObject, found := uniformLocation(location); found {
		contextCall("uniform1f", webglObject, v0)
	}
}

// Uniform2f is glUniform2f.
func Uniform2f(location int32, v0, v1 float32) {
	if webglObject, found := uniformLocation(location); found {
		contextCall("uniform2f", webglObject, v0, v1)
	}
}

// Uniform3f is glUniform3f.
func Uniform3f(location int32, v0, v1, v2 float32) {
	if webglObject, found := uniformLocation(location); found {
		contextCall("uniform3f", webglObject, v0, v1, v2)
	}
}

// Uniform4f is glUniform4f.
func Uniform4f(location int32, v0, v1, v2, v3 float32) {
	if webglObject, found := uniformLocation(location); found {
		contextCall("uniform4f", webglObject, v0, v1, v2, v3)
	}
}

// Uniform1i is glUniform1i.
func Uniform1i(location int32, v0 int32) {
	if webglObject, found := uniformLocation(location); found {
		contextCall("uniform1i", webglObject, v0)
	}
}

// Uniform2i is glUniform2i.
func Uniform2i(location int32, v0, v1 int32) {
	if webglObject, found := uniformLocation(location); found {
		contextCall("uniform2i", webglObject, v0, v1)
	}
}

// Uniform3i is glUniform3i.
func Uniform3i(location int32, v0, v1, v2 int32) {
	if webglObject, found := uniformLocation(location); found {
		contextCall("uniform3i", webglObject, v0, v1, v2)
	}
}

// Uniform4i is glUniform4i.
func Uniform4i(location int32, v0, v1, v2, v3 int32) {
	if webglObject, found := uniformLocation(location); found {
		contextCall("uniform4i", webglObject, v0, v1, v2, v3)
	}
}

// UniformFloats is glUniform1fv to glUniform4fv, componentCount the floats
// per value, of the float32 values a CX program packed in uniformBytes.
func UniformFloats(componentCount int, location int32, count int32, uniformBytes []byte) {
	webglObject, found := uniformLocation(location)
	if !found {
		return
	}
	if limitBytes := int(count) * componentCount * 4; limitBytes < len(uniformBytes) {
		uniformBytes = uniformBytes[:limitBytes]
	}
	contextCall("uniform"+strconv.Itoa(componentCount)+"fv", webglObject, stagingPackedFloatsCopy(uniformBytes))
}

// UniformIntegers is glUniform1iv to glUniform4iv.
func UniformIntegers(componentCount int, location int32, count int32, uniformBytes []byte) {
	webglObject, found := uniformLocation(location)
	if !found {
		return
	}
	values := integersFromBytes(uniformBytes)
	if limit := int(count) * componentCount; limit < len(values) {
		values = values[:limit]
	}
	array := js.Global().Get("Int32Array").New(len(values))
	for index, integerValue := range values {
		array.SetIndex(index, integerValue)
	}
	contextCall("uniform"+strconv.Itoa(componentCount)+"iv", webglObject, array)
}

// UniformMatrices is glUniformMatrix2fv to glUniformMatrix4fv, componentCount the
// rows and columns.
func UniformMatrices(componentCount int, location int32, count int32, transpose bool, uniformBytes []byte) {
	webglObject, found := uniformLocation(location)
	if !found {
		return
	}
	if limitBytes := int(count) * componentCount * componentCount * 4; limitBytes < len(uniformBytes) {
		uniformBytes = uniformBytes[:limitBytes]
	}
	contextCall("uniformMatrix"+strconv.Itoa(componentCount)+"fv", webglObject, transpose, stagingPackedFloatsCopy(uniformBytes))
}

// GenBuffers is glGenBuffers of one buffer.
func GenBuffers() uint32 { return webglState.WebglBuffers.NameTableAdd(contextCall("createBuffer")) }

// DeleteBuffers is glDeleteBuffers of one buffer.
func DeleteBuffers(buffer uint32) {
	contextCall("deleteBuffer", webglState.WebglBuffers.NameTableRemove(buffer))
}

// BindBuffer is glBindBuffer.
func BindBuffer(target, buffer uint32) {
	if target == enumArrayBuffer {
		webglState.WebglArrayBufferCurrent = buffer
	}
	contextCall("bindBuffer", target, webglState.WebglBuffers.NameTableObject(buffer))
}

// BufferData is glBufferData of the bytes of contents.
func BufferData(target uint32, sizeBytes int, contents []byte, usage uint32) {
	if len(contents) < sizeBytes {
		contextCall("bufferData", target, sizeBytes, usage)
		return
	}
	contextCall("bufferData", target, stagingBytesCopy(contents[:sizeBytes]), usage, 0, sizeBytes)
}

// BufferSubData is glBufferSubData.
func BufferSubData(target uint32, offset int, sizeBytes int, contents []byte) {
	if len(contents) < sizeBytes {
		sizeBytes = len(contents)
	}
	contextCall("bufferSubData", target, offset, stagingBytesCopy(contents[:sizeBytes]), 0, sizeBytes)
}

// GenVertexArrays is glGenVertexArrays of one vertex array.
func GenVertexArrays() uint32 {
	return webglState.WebglVertexArrays.NameTableAdd(contextCall("createVertexArray"))
}

// DeleteVertexArrays is glDeleteVertexArrays of one vertex array.
func DeleteVertexArrays(array uint32) {
	contextCall("deleteVertexArray", webglState.WebglVertexArrays.NameTableRemove(array))
}

// BindVertexArray is glBindVertexArray.
func BindVertexArray(array uint32) {
	webglState.WebglVertexArrayCurrent = array
	contextCall("bindVertexArray", webglState.WebglVertexArrays.NameTableObject(array))
}

// PtrOffset is gl.PtrOffset: the offset into the bound buffer that
// VertexAttribPointer and DrawElements take.
func PtrOffset(offset int) *int {
	return &offset
}

func offsetBytes(offset *int) int {
	if offset == nil {
		return 0
	}
	return *offset
}

// VertexAttribPointer is glVertexAttribPointer with an offset into the bound
// buffer, nil for 0.
func VertexAttribPointer(index uint32, componentCount int32, kind uint32, normalized bool, stride int32, offset *int) {
	contextCall("vertexAttribPointer", index, componentCount, kind, normalized, stride, offsetBytes(offset))
}

// EnableVertexAttribArray is glEnableVertexAttribArray.
func EnableVertexAttribArray(index uint32) { contextCall("enableVertexAttribArray", index) }

// DisableVertexAttribArray is glDisableVertexAttribArray.
func DisableVertexAttribArray(index uint32) { contextCall("disableVertexAttribArray", index) }

// VertexAttrib4f is glVertexAttrib4f, the value of an attribute whose array
// is disabled.
func VertexAttrib4f(index uint32, x, y, z, w float32) {
	contextCall("vertexAttrib4f", index, x, y, z, w)
}

// DrawArrays is glDrawArrays.
func DrawArrays(mode uint32, first, count int32) {
	programMatricesUpload()
	contextCall("drawArrays", mode, first, count)
}

// DrawArraysInstanced is glDrawArraysInstanced.
func DrawArraysInstanced(mode uint32, first, count, instanceCount int32) {
	programMatricesUpload()
	contextCall("drawArraysInstanced", mode, first, count, instanceCount)
}

// VertexAttribDivisor is glVertexAttribDivisor.
func VertexAttribDivisor(index, divisor uint32) { contextCall("vertexAttribDivisor", index, divisor) }

// DrawElements is glDrawElements with an offset into the bound element
// buffer, nil for 0.
func DrawElements(mode uint32, count int32, kind uint32, offset *int) {
	programMatricesUpload()
	contextCall("drawElements", mode, count, kind, offsetBytes(offset))
}

// DrawBuffers is glDrawBuffers.
func DrawBuffers(buffers []uint32) {
	array := js.Global().Get("Array").New(len(buffers))
	for index, buffer := range buffers {
		array.SetIndex(index, buffer)
	}
	contextCall("drawBuffers", array)
}

// BufferClearFloats is glClearBufferfv.
func BufferClearFloats(buffer uint32, drawBuffer int32, values []float32) {
	contextCall("clearBufferfv", buffer, drawBuffer, stagingFloatsCopy(values))
}

// BufferClearIntegers is glClearBufferiv.
func BufferClearIntegers(buffer uint32, drawBuffer int32, values []int32) {
	array := js.Global().Get("Int32Array").New(len(values))
	for index, integerValue := range values {
		array.SetIndex(index, integerValue)
	}
	contextCall("clearBufferiv", buffer, drawBuffer, array)
}

// BufferClearUnsignedIntegers is glClearBufferuiv.
func BufferClearUnsignedIntegers(buffer uint32, drawBuffer int32, values []uint32) {
	array := js.Global().Get("Uint32Array").New(len(values))
	for index, integerValue := range values {
		array.SetIndex(index, integerValue)
	}
	contextCall("clearBufferuiv", buffer, drawBuffer, array)
}

// GenTextures is glGenTextures of one texture.
func GenTextures() uint32 {
	return webglState.WebglTextures.NameTableAdd(contextCall("createTexture"))
}

// DeleteTextures is glDeleteTextures of one texture.
func DeleteTextures(texture uint32) {
	contextCall("deleteTexture", webglState.WebglTextures.NameTableRemove(texture))
	delete(webglState.WebglTextureSizes, texture)
	if webglState.WebglTextureCurrent == texture {
		webglState.WebglTextureCurrent = 0
	}
}

// BindTexture is glBindTexture.
func BindTexture(target, texture uint32) {
	if target == enumTexture2D {
		webglState.WebglTextureCurrent = texture
	}
	contextCall("bindTexture", target, webglState.WebglTextures.NameTableObject(texture))
}

// ActiveTexture is glActiveTexture.
func ActiveTexture(unit uint32) { contextCall("activeTexture", unit) }

// TexParameteri is glTexParameteri.
func TexParameteri(target, parameter uint32, parameterValue int32) {
	contextCall("texParameteri", target, parameter, parameterValue)
}

// GenerateMipmap is glGenerateMipmap.
func GenerateMipmap(target uint32) { contextCall("generateMipmap", target) }

// TexImage2D is glTexImage2D of the pixels a CX program loaded, float32
// values when kind is FLOAT.
func TexImage2D(target uint32, level, internalFormat, width, height, border int32, format, kind uint32, pixels []byte) {
	if target == enumTexture2D && level == 0 {
		webglState.WebglTextureSizes[webglState.WebglTextureCurrent] = [2]int32{width, height}
	}
	var source js.Value
	switch {
	case len(pixels) == 0:
		source = js.Null()
	case kind == enumFloat:
		source = stagingPackedFloatsCopy(pixels)
	default:
		source = stagingBytesCopy(pixels).Call("subarray", 0, len(pixels))
	}
	contextCall("texImage2D", target, level, internalFormat, width, height, border, format, kind, source)
}

// TextureSize returns the width and height of level 0 of the texture bound
// to TEXTURE_2D, which glGetTexLevelParameteriv reads on the desktop.
func TextureSize() (int32, int32) {
	textureDimensions := webglState.WebglTextureSizes[webglState.WebglTextureCurrent]
	return textureDimensions[0], textureDimensions[1]
}

// GenFramebuffers is glGenFramebuffers of one framebuffer.
func GenFramebuffers() uint32 {
	return webglState.WebglFramebuffers.NameTableAdd(contextCall("createFramebuffer"))
}

// DeleteFramebuffers is glDeleteFramebuffers of one framebuffer.
func DeleteFramebuffers(framebuffer uint32) {
	contextCall("deleteFramebuffer", webglState.WebglFramebuffers.NameTableRemove(framebuffer))
}

// BindFramebuffer is glBindFramebuffer.
func BindFramebuffer(target, framebuffer uint32) {
	contextCall("bindFramebuffer", target, webglState.WebglFramebuffers.NameTableObject(framebuffer))
}

// CheckFramebufferStatus is glCheckFramebufferStatus.
func CheckFramebufferStatus(target uint32) uint32 {
	return uint32(contextCall("checkFramebufferStatus", target).Int())
}

// FramebufferTexture2D is glFramebufferTexture2D.
func FramebufferTexture2D(target, attachment, textureTarget, texture uint32, level int32) {
	contextCall("framebufferTexture2D", target, attachment, textureTarget, webglState.WebglTextures.NameTableObject(texture), level)
}

// GenRenderbuffers is glGenRenderbuffers of one renderbuffer.
func GenRenderbuffers() uint32 {
	return webglState.WebglRenderbuffers.NameTableAdd(contextCall("createRenderbuffer"))
}

// DeleteRenderbuffers is glDeleteRenderbuffers of one renderbuffer.
func DeleteRenderbuffers(renderbuffer uint32) {
	contextCall("deleteRenderbuffer", webglState.WebglRenderbuffers.NameTableRemove(renderbuffer))
}

// BindRenderbuffer is glBindRenderbuffer.
func BindRenderbuffer(target, renderbuffer uint32) {
	contextCall("bindRenderbuffer", target, webglState.WebglRenderbuffers.NameTableObject(renderbuffer))
}

// FramebufferRenderbuffer is glFramebufferRenderbuffer.
func FramebufferRenderbuffer(target, attachment, renderbufferTarget, renderbuffer uint32) {
	contextCall("framebufferRenderbuffer", target, attachment, renderbufferTarget, webglState.WebglRenderbuffers.NameTableObject(renderbuffer))
}

// RenderbufferStorage is glRenderbufferStorage. The unsized
// DEPTH_COMPONENT of the desktop is DEPTH_COMPONENT16 in WebGL2.
func RenderbufferStorage(target, internalFormat uint32, width, height int32) {
	if internalFormat == 0x1902 {
		internalFormat = 0x81A5
	}
	contextCall("renderbufferStorage", target, internalFormat, width, height)
}
