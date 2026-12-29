//go:build !nocxos

package osopcodes

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// OpOsExit is os.Exit. It ends the run and never the process.
func OpOsExit(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramTerminal.ScreenRawSet(false)
	prgrm.ProgramExitHalt(inputs[0].I32Get(prgrm))
}
