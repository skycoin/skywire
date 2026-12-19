package compileropcodes

import (
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-output"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	// GCREACH: t3-cx-core-ast owns the heap. The library holds the programs
	// the Go compiler builds, which allocate while it parses (D152).
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// Compiler is the Go compiler of cx. CompilerSourcesParse parses, checks and
// adds *init, compiled with the library operations operations and the output
// mode mode. CompilerProgramLower lowers a program without errors to an image
// file, or returns why it does not lower. Both allocate.
type Compiler interface {
	CompilerSourcesParse(names [][]byte, sources [][]byte, operations *opcodetable.OpcodeSet, mode output.Mode) CompilerParse
	CompilerProgramLower(prgrm *ast.CXProgram) (file []byte, problem []byte)
}
