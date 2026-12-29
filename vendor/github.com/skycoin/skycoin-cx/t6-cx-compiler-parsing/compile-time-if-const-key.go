package parsing

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// compileTimeIfConstKey is the package and the name of a const a condition
// may read.
type compileTimeIfConstKey struct {
	constKeyPackageName ast.CXNameText
	constKeyConstName   ast.CXNameText
}
