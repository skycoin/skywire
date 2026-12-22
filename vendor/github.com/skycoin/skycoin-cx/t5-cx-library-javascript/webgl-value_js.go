package javascript

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"

	webgl "github.com/skycoin/skycoin-cx/t0-cx-library-webgl"
)

// opWebglContext is the WebGL2 context sys/gl draws on, undefined before
// gl.Init, so a program can call what sys/gl does not have, such as
// texImage2D of a video.
func opWebglContext(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(webgl.ContextObject()))
}

// opWebglTexture is the WebGLTexture of a texture name of gl.GenTextures.
func opWebglTexture(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(webgl.TextureObject(uint32(inputs[0].I32Get(prgrm)))))
}
