//go:build cxfx

package graphics

import (
	"image/gif"
	"runtime"

	"github.com/go-gl/glfw/v3.3/glfw"
	"github.com/skycoin/gltext"

	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// State holds every resource a cxfx program creates, in fixed tables an
// i32 handle indexes. GLFW and GL objects belong to the process, so there is
// one state, see #432.
type State struct {
	CxfxWindowTable        [WindowCountMax]*glfw.Window
	CxfxFontTable          [FontCountMax]*gltext.Font
	CxfxTexturePixelsTable [TexturePixelsCountMax]TexturePixels
	CxfxGifTable           [GifCountMax]*gif.GIF

	// CxfxCallbackI32I32Table holds the functions of the i32 callbacks, resolved
	// at compile time.
	CxfxCallbackI32I32Table [CallbackI32I32CountMax]ast.CXFunctionGid
	CxfxCallbackI32I32Count int32

	// CxfxAppCallbackTable is the callback of each event type.
	CxfxAppCallbackTable [AppEventCount]Callback

	// CxfxCallbackInputs are views of CxfxCallbackInputBytes that a callback
	// passes to execute.Callback, so an event allocates nothing.
	CxfxCallbackInputBytes [CallbackInputCountMax][8]byte
	CxfxCallbackInputs     [CallbackInputCountMax][]byte

	// CxfxTextBuffer is the scratch a GL name is copied into with a NUL.
	CxfxTextBuffer []byte

	// CxfxShaderSource holds the arguments of glShaderSource. It is on the
	// heap, since cgo rejects a pointer to a global that holds a pointer, and
	// CxfxShaderSourcePinner pins program memory while GL reads the source.
	CxfxShaderSource       *ShaderSourceArgument
	CxfxShaderSourcePinner runtime.Pinner

	// CxfxCallPool holds the text of one opcode call, a cleaned program path,
	// and is reset when the call starts, see D139 on #412.
	CxfxCallPool stringpool.StringPool

	// CxfxGlfwInitialized is set once glfw.Init has run.
	CxfxGlfwInitialized bool
}
