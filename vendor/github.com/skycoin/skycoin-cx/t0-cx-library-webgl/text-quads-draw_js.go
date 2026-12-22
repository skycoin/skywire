package webgl

// The WebGL2 enums TextQuadsDraw reads and sets, from
// https://registry.khronos.org/webgl/specs/latest/2.0/.
const (
	enumViewport              = 0x0BA2
	enumDepthTest             = 0x0B71
	enumBlend                 = 0x0BE2
	enumBlendSourceRGB        = 0x80C9
	enumBlendDestinationRGB   = 0x80C8
	enumBlendSourceAlpha      = 0x80CB
	enumBlendDestinationAlpha = 0x80CA
	enumSourceAlpha           = 0x0302
	enumOneMinusSourceAlpha   = 0x0303
	enumActiveTexture         = 0x84E0
	enumTexture0              = 0x84C0
)

// TextQuadsDraw draws the glyph quads of a font atlas texture with the
// current color, as gltext draws text on the desktop. vertices holds four
// corners a quad, each x, y, s and t, in pixels with y up from the text
// origin, which is originX pixels from the left of the viewport and
// originYFromTop pixels down from its top. The current modelview matrix
// applies before the origin, and every state TextQuadsDraw changes is put
// back after it.
func TextQuadsDraw(texture uint32, originX, originYFromTop float32, vertices []float32) {
	context := webglState.WebglContext
	if context.IsUndefined() || len(vertices) < 16 {
		return
	}
	viewport := context.Call("getParameter", enumViewport)
	viewportLeft, viewportBottom := viewport.Index(0).Float(), viewport.Index(1).Float()
	viewportWidth, viewportHeight := viewport.Index(2).Float(), viewport.Index(3).Float()
	depthTestEnabled := context.Call("isEnabled", enumDepthTest).Bool()
	blendEnabled := context.Call("isEnabled", enumBlend).Bool()
	blendFactors := [4]int{
		context.Call("getParameter", enumBlendSourceRGB).Int(),
		context.Call("getParameter", enumBlendDestinationRGB).Int(),
		context.Call("getParameter", enumBlendSourceAlpha).Int(),
		context.Call("getParameter", enumBlendDestinationAlpha).Int(),
	}
	activeTextureUnit := context.Call("getParameter", enumActiveTexture).Int()
	textureSaved := webglState.WebglTextureCurrent
	texture2DEnabledSaved := webglState.WebglTexture2DEnabled
	environmentModeSaved := webglState.WebglTextureEnvironmentMode
	projectionTop := &webglState.WebglProjectionStack[len(webglState.WebglProjectionStack)-1]
	modelViewTop := &webglState.WebglModelViewStack[len(webglState.WebglModelViewStack)-1]
	projectionSaved, modelViewSaved := *projectionTop, *modelViewTop

	*projectionTop = MatrixColumnMajorOrtho(viewportLeft, viewportWidth, viewportBottom, viewportHeight, 0, 1)
	*modelViewTop = MatrixColumnMajorMultiply(MatrixColumnMajorTranslate(originX, float32(viewportHeight)-originYFromTop, 0), modelViewSaved)
	context.Call("disable", enumDepthTest)
	context.Call("enable", enumBlend)
	context.Call("blendFunc", enumSourceAlpha, enumOneMinusSourceAlpha)
	context.Call("activeTexture", enumTexture0)
	BindTexture(enumTexture2D, texture)
	webglState.WebglTexture2DEnabled = true
	webglState.WebglTextureEnvironmentMode = enumModulate

	Begin(enumQuads)
	for corner := 0; corner+4 <= len(vertices); corner += 4 {
		TexCoord2f(vertices[corner+2], vertices[corner+3])
		Vertex2f(vertices[corner], vertices[corner+1])
	}
	End()

	*projectionTop, *modelViewTop = projectionSaved, modelViewSaved
	webglState.WebglTexture2DEnabled = texture2DEnabledSaved
	webglState.WebglTextureEnvironmentMode = environmentModeSaved
	BindTexture(enumTexture2D, textureSaved)
	context.Call("activeTexture", activeTextureUnit)
	context.Call("blendFuncSeparate", blendFactors[0], blendFactors[1], blendFactors[2], blendFactors[3])
	if !blendEnabled {
		context.Call("disable", enumBlend)
	}
	if depthTestEnabled {
		context.Call("enable", enumDepthTest)
	}
}
