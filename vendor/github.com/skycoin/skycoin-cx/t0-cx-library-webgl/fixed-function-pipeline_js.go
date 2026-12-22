package webgl

import (
	"errors"
	"syscall/js"
)

// The OpenGL enums of the fixed pipeline, from
// https://registry.khronos.org/OpenGL/api/GL/glcorearb.h and gl.h.
const (
	enumTriangles        = 0x0004
	enumTriangleStrip    = 0x0005
	enumTriangleFan      = 0x0006
	enumQuads            = 0x0007
	enumQuadStrip        = 0x0008
	enumPolygon          = 0x0009
	enumModelView        = 0x1700
	enumProjection       = 0x1701
	enumTexture          = 0x1702
	enumTexture2D        = 0x0DE1
	enumTextureEnvMode   = 0x2200
	enumModulate         = 0x2100
	enumReplace          = 0x1E01
	enumDecal            = 0x2101
	enumArrayBuffer      = 0x8892
	enumStreamDraw       = 0x88E0
	enumFloat            = 0x1406
	enumVertexShader     = 0x8B31
	enumFragmentShader   = 0x8B30
	enumInvalidOperation = 0x0502
	enumStackOverflow    = 0x0503
	enumStackUnderflow   = 0x0504
)

// immediateVertexFloats is the size of a vertex between Begin and End: x, y,
// z, red, green, blue, alpha, s and t.
const immediateVertexFloats = 9

const immediateVertexShaderSource = `#version 300 es
layout(location = 0) in vec4 cxfxPosition;
layout(location = 1) in vec4 cxfxColor;
layout(location = 2) in vec2 cxfxTextureCoordinate;
uniform mat4 cxfxMatrix;
out vec4 cxfxVertexColor;
out vec2 cxfxVertexTextureCoordinate;
void main() {
	gl_Position = cxfxMatrix * cxfxPosition;
	gl_PointSize = 1.0;
	cxfxVertexColor = cxfxColor;
	cxfxVertexTextureCoordinate = cxfxTextureCoordinate;
}
`

// The texture modes of the fragment shader: 0 no texture, 1 MODULATE, 2
// REPLACE and 3 DECAL.
const immediateFragmentShaderSource = `#version 300 es
precision mediump float;
in vec4 cxfxVertexColor;
in vec2 cxfxVertexTextureCoordinate;
uniform sampler2D cxfxSampler;
uniform int cxfxTextureMode;
out vec4 cxfxFragmentColor;
void main() {
	vec4 color = cxfxVertexColor;
	if (cxfxTextureMode != 0) {
		vec4 texel = texture(cxfxSampler, cxfxVertexTextureCoordinate);
		if (cxfxTextureMode == 1) {
			color = color * texel;
		} else if (cxfxTextureMode == 2) {
			color = texel;
		} else {
			color = vec4(mix(color.rgb, texel.rgb, texel.a), color.a);
		}
	}
	cxfxFragmentColor = color;
}
`

// fixedPipelineInit compiles the shader of the fixed pipeline and resets the
// matrix stacks and the current color.
func fixedPipelineInit() error {
	context := webglState.WebglContext
	program := context.Call("createProgram")
	for _, shaderSource := range []struct {
		kind   int
		source string
	}{{enumVertexShader, immediateVertexShaderSource}, {enumFragmentShader, immediateFragmentShaderSource}} {
		shader := context.Call("createShader", shaderSource.kind)
		context.Call("shaderSource", shader, shaderSource.source)
		context.Call("compileShader", shader)
		if !context.Call("getShaderParameter", shader, 0x8B81).Bool() {
			return errors.New("the fixed pipeline shader does not compile: " + context.Call("getShaderInfoLog", shader).String())
		}
		context.Call("attachShader", program, shader)
	}
	context.Call("linkProgram", program)
	if !context.Call("getProgramParameter", program, 0x8B82).Bool() {
		return errors.New("the fixed pipeline program does not link: " + context.Call("getProgramInfoLog", program).String())
	}
	webglState.WebglImmediateProgram = program
	webglState.WebglImmediateMatrixLocation = context.Call("getUniformLocation", program, "cxfxMatrix")
	webglState.WebglImmediateTextureModeLocation = context.Call("getUniformLocation", program, "cxfxTextureMode")
	webglState.WebglImmediateSamplerLocation = context.Call("getUniformLocation", program, "cxfxSampler")
	webglState.WebglImmediateBuffer = context.Call("createBuffer")
	webglState.WebglImmediateVertexArray = context.Call("createVertexArray")
	context.Call("bindVertexArray", webglState.WebglImmediateVertexArray)
	context.Call("bindBuffer", enumArrayBuffer, webglState.WebglImmediateBuffer)
	stride := immediateVertexFloats * 4
	context.Call("enableVertexAttribArray", 0)
	context.Call("vertexAttribPointer", 0, 3, enumFloat, false, stride, 0)
	context.Call("enableVertexAttribArray", 1)
	context.Call("vertexAttribPointer", 1, 4, enumFloat, false, stride, 12)
	context.Call("enableVertexAttribArray", 2)
	context.Call("vertexAttribPointer", 2, 2, enumFloat, false, stride, 28)
	context.Call("bindVertexArray", nil)
	context.Call("bindBuffer", enumArrayBuffer, nil)

	webglState.WebglMatrixMode = enumModelView
	webglState.WebglModelViewStack = []MatrixColumnMajor{MatrixColumnMajorIdentity}
	webglState.WebglProjectionStack = []MatrixColumnMajor{MatrixColumnMajorIdentity}
	webglState.WebglTextureStack = []MatrixColumnMajor{MatrixColumnMajorIdentity}
	webglState.WebglColor = [4]float32{1, 1, 1, 1}
	webglState.WebglTextureEnvironmentMode = enumModulate
	return nil
}

// matrixStackCurrent returns the stack MatrixMode chose.
func matrixStackCurrent() *[]MatrixColumnMajor {
	switch webglState.WebglMatrixMode {
	case enumProjection:
		return &webglState.WebglProjectionStack
	case enumTexture:
		return &webglState.WebglTextureStack
	}
	return &webglState.WebglModelViewStack
}

// matrixCurrentMultiply multiplies the top of the current stack by matrix,
// as every OpenGL matrix call does.
func matrixCurrentMultiply(matrix MatrixColumnMajor) {
	stack := *matrixStackCurrent()
	if len(stack) == 0 {
		return
	}
	stack[len(stack)-1] = MatrixColumnMajorMultiply(stack[len(stack)-1], matrix)
}

// matrixModelViewTop and matrixProjectionTop return the matrices a draw uses.
func matrixModelViewTop() MatrixColumnMajor {
	if len(webglState.WebglModelViewStack) == 0 {
		return MatrixColumnMajorIdentity
	}
	return webglState.WebglModelViewStack[len(webglState.WebglModelViewStack)-1]
}

func matrixProjectionTop() MatrixColumnMajor {
	if len(webglState.WebglProjectionStack) == 0 {
		return MatrixColumnMajorIdentity
	}
	return webglState.WebglProjectionStack[len(webglState.WebglProjectionStack)-1]
}

// MatrixMode is glMatrixMode.
func MatrixMode(mode uint32) {
	webglState.WebglMatrixMode = mode
}

// LoadIdentity is glLoadIdentity.
func LoadIdentity() {
	stack := *matrixStackCurrent()
	if len(stack) > 0 {
		stack[len(stack)-1] = MatrixColumnMajorIdentity
	}
}

// PushMatrix is glPushMatrix.
func PushMatrix() {
	stack := matrixStackCurrent()
	if len(*stack) >= 32 {
		webglState.WebglErrorPending = enumStackOverflow
		return
	}
	*stack = append(*stack, (*stack)[len(*stack)-1])
}

// PopMatrix is glPopMatrix.
func PopMatrix() {
	stack := matrixStackCurrent()
	if len(*stack) <= 1 {
		webglState.WebglErrorPending = enumStackUnderflow
		return
	}
	*stack = (*stack)[:len(*stack)-1]
}

// Rotatef is glRotatef.
func Rotatef(angle, x, y, z float32) {
	matrixCurrentMultiply(MatrixColumnMajorRotate(angle, x, y, z))
}

// Translatef is glTranslatef.
func Translatef(x, y, z float32) {
	matrixCurrentMultiply(MatrixColumnMajorTranslate(x, y, z))
}

// Scalef is glScalef.
func Scalef(x, y, z float32) {
	matrixCurrentMultiply(MatrixColumnMajorScale(x, y, z))
}

// Ortho is glOrtho.
func Ortho(left, right, bottom, top, near, far float64) {
	matrixCurrentMultiply(MatrixColumnMajorOrtho(left, right, bottom, top, near, far))
}

// Frustum is glFrustum.
func Frustum(left, right, bottom, top, near, far float64) {
	matrixCurrentMultiply(MatrixColumnMajorFrustum(left, right, bottom, top, near, far))
}

// Color3f is glColor3f.
func Color3f(red, green, blue float32) {
	webglState.WebglColor = [4]float32{red, green, blue, 1}
}

// Color4f is glColor4f.
func Color4f(red, green, blue, alpha float32) {
	webglState.WebglColor = [4]float32{red, green, blue, alpha}
}

// TexCoord2f is glTexCoord2f.
func TexCoord2f(s, t float32) {
	webglState.WebglTextureCoordinate = [2]float32{s, t}
}

// TexCoord2d is glTexCoord2d.
func TexCoord2d(s, t float64) {
	webglState.WebglTextureCoordinate = [2]float32{float32(s), float32(t)}
}

// Normal3f is glNormal3f. The fixed pipeline here has no lighting, so the
// normal is not kept.
func Normal3f(x, y, z float32) {}

// EnableClientState is glEnableClientState. Client arrays are not drawn.
func EnableClientState(array uint32) {}

// DisableClientState is glDisableClientState. Client arrays are not drawn.
func DisableClientState(array uint32) {}

// TexEnvi is glTexEnvi for GL_TEXTURE_ENV_MODE.
func TexEnvi(target uint32, pname uint32, param int32) {
	if pname == enumTextureEnvMode {
		webglState.WebglTextureEnvironmentMode = param
	}
}

// Begin is glBegin.
func Begin(mode uint32) {
	webglState.WebglPrimitive = mode
	webglState.WebglVertices = webglState.WebglVertices[:0]
}

// Vertex2f is glVertex2f.
func Vertex2f(x, y float32) {
	Vertex3f(x, y, 0)
}

// Vertex3f is glVertex3f.
func Vertex3f(x, y, z float32) {
	color := webglState.WebglColor
	coordinate := webglState.WebglTextureCoordinate
	webglState.WebglVertices = append(webglState.WebglVertices, x, y, z, color[0], color[1], color[2], color[3], coordinate[0], coordinate[1])
}

// End is glEnd: it draws the vertices since Begin with the fixed pipeline
// shader, then puts back the program, vertex array and buffer of the
// program.
func End() {
	vertices := webglState.WebglVertices
	mode := webglState.WebglPrimitive
	switch mode {
	case enumQuads:
		vertices = immediateQuadsTriangulate(vertices)
		mode = enumTriangles
	case enumQuadStrip:
		mode = enumTriangleStrip
	case enumPolygon:
		mode = enumTriangleFan
	}
	count := len(vertices) / immediateVertexFloats
	if count == 0 || webglState.WebglContext.IsUndefined() || mode > enumTriangleFan {
		return
	}
	context := webglState.WebglContext
	context.Call("useProgram", webglState.WebglImmediateProgram)
	context.Call("bindVertexArray", webglState.WebglImmediateVertexArray)
	context.Call("bindBuffer", enumArrayBuffer, webglState.WebglImmediateBuffer)
	stagingFloatsCopy(vertices)
	context.Call("bufferData", enumArrayBuffer, webglState.WebglStagingBytes, enumStreamDraw, 0, len(vertices)*4)
	matrix := MatrixColumnMajorMultiply(matrixProjectionTop(), matrixModelViewTop())
	context.Call("uniformMatrix4fv", webglState.WebglImmediateMatrixLocation, false, stagingFloatsCopy(matrix[:]))
	textureMode := 0
	if webglState.WebglTexture2DEnabled && webglState.WebglTextureCurrent != 0 {
		switch webglState.WebglTextureEnvironmentMode {
		case enumReplace:
			textureMode = 2
		case enumDecal:
			textureMode = 3
		default:
			textureMode = 1
		}
	}
	context.Call("uniform1i", webglState.WebglImmediateTextureModeLocation, textureMode)
	context.Call("uniform1i", webglState.WebglImmediateSamplerLocation, 0)
	context.Call("drawArrays", mode, 0, count)
	context.Call("bindVertexArray", webglState.WebglVertexArrays.NameTableObject(webglState.WebglVertexArrayCurrent))
	context.Call("bindBuffer", enumArrayBuffer, webglState.WebglBuffers.NameTableObject(webglState.WebglArrayBufferCurrent))
	context.Call("useProgram", programCurrentObject())
	webglState.WebglVertices = webglState.WebglVertices[:0]
}

// immediateQuadsTriangulate turns each four vertices into two triangles.
func immediateQuadsTriangulate(vertices []float32) []float32 {
	triangles := webglState.WebglImmediateTriangles[:0]
	quadFloats := 4 * immediateVertexFloats
	for start := 0; start+quadFloats <= len(vertices); start += quadFloats {
		for _, corner := range [6]int{0, 1, 2, 0, 2, 3} {
			offset := start + corner*immediateVertexFloats
			triangles = append(triangles, vertices[offset:offset+immediateVertexFloats]...)
		}
	}
	webglState.WebglImmediateTriangles = triangles
	return triangles
}

// programCurrentObject is the program UseProgram made current, or null when
// it did not link, which leaves the fixed pipeline.
func programCurrentObject() js.Value {
	if !webglState.WebglProgramsLinked[webglState.WebglProgramCurrent] {
		return js.Null()
	}
	return webglState.WebglPrograms.NameTableObject(webglState.WebglProgramCurrent)
}

// programMatricesUpload sets the gl_ModelViewMatrix and gl_ProjectionMatrix
// of a #version 1xx shader of the current program before it draws.
func programMatricesUpload() {
	program := webglState.WebglProgramCurrent
	if location, found := webglState.WebglProgramModelViewLocations[program]; found {
		matrix := matrixModelViewTop()
		webglState.WebglContext.Call("uniformMatrix4fv", location, false, stagingFloatsCopy(matrix[:]))
	}
	if location, found := webglState.WebglProgramProjectionLocations[program]; found {
		matrix := matrixProjectionTop()
		webglState.WebglContext.Call("uniformMatrix4fv", location, false, stagingFloatsCopy(matrix[:]))
	}
}
