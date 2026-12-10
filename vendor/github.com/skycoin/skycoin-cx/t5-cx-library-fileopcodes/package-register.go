//go:build !nocxos

package fileopcodes

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-opcodes" // thin: only LibraryLink; registration API, keep
)

// PackageRegister links the osproc library. The file functions are the
// opcodes of opcodetable.OpcodeGroupFile, which FileOpcodeDispatch runs.
func PackageRegister(prgrm *ast.CXProgram) {
	LibraryOsprocRegister(prgrm)
}

// LibraryOsprocRegister links osproc.Run, the one library call of the osproc
// library. Its other functions are the opcodes of
// opcodetable.OpcodeGroupOsproc, which OsprocOpcodeDispatch runs.
func LibraryOsprocRegister(prgrm *ast.CXProgram) {
	prgrm.ProgramOsprocRun = func(command []byte, outputSizeMaxBytes int32, timeoutMilliseconds int32, directory []byte) (int32, int32, []byte) {
		return OsprocProgramCommandRun(prgrm, command, outputSizeMaxBytes, timeoutMilliseconds, directory)
	}
	opcodes.LibraryLink(opcodetable.LibraryCodeOsproc, LibraryOsprocDispatch)
}
