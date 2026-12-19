package astbuild

import (
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// importScopedShorthandKey is the expression of a shorthand.
type importScopedShorthandKey struct {
	index     int
	operation ast.CXOperationType
}
