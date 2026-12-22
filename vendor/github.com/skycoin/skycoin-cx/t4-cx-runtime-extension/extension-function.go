package extension

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// Function is one CX function of a library.
type Function struct {
	// FunctionName is the name a CX program calls, package and function,
	// such as tcell.CellSet.
	FunctionName string
	// FunctionInputs and FunctionOutputs are the CX types separated by
	// spaces, as the opcode tables write them: an atomic type such as i32 or
	// str, a slice such as []ui8 or [][]ui8, or a struct as name:package.Struct.
	FunctionInputs  string
	FunctionOutputs string
	// FunctionRun runs the function on the old loop. It reads inputs and
	// writes outputs with the getters and setters of ast.CXValue.
	FunctionRun ast.OpcodeGoFunction
	// FunctionVmRun is the vm form of a function that takes and returns
	// only scalars, nil when it runs on the old loop only.
	FunctionVmRun ast.ExtensionVmFunction
}
