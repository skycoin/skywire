//go:build cxfx

package graphics

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// Callback is the CX function an event calls and the window it passes.
type Callback struct {
	CallbackWindow int32
	// CallbackFunction is the function, resolved at compile time.
	CallbackFunction ast.CXFunctionGid
	CallbackSet      bool
}
