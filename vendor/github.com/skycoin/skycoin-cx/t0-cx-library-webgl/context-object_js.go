package webgl

import (
	"syscall/js"
)

// ContextObject is the WebGL2 context of the window made current, undefined
// before Init.
func ContextObject() js.Value { return webglState.WebglContext }

// TextureObject is the WebGLTexture of a texture name GenTextures returned,
// null for a name it did not.
func TextureObject(texture uint32) js.Value { return webglState.WebglTextures.NameTableObject(texture) }
