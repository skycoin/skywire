package compileropcodes

import (
	// GCREACH: t3-cx-core-ast owns the heap. The library holds the programs
	// the Go compiler builds, which allocate while it parses (D152).
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// CompilerParse is what the Go compiler gives back for the source files of
// one program. CompilerParseProgram is nil after a syntax error, and
// CompilerParseTypes is the type table of its declarations, nil when it has
// errors.
type CompilerParse struct {
	CompilerParseProgram  *ast.CXProgram
	CompilerParseErrors   []CompilerError
	CompilerParsePackages []CompilerPackage
	CompilerParseTypes    []byte
}
