package astbuild

import (
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// importScopedDirectiveKey is a line of a file.
type importScopedDirectiveKey struct {
	file ast.SourceFileGid
	line int
}
