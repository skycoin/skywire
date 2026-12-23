package ast

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// ExtensionFunction is one registered function. ExtensionFunctionLibrary is
// the row of ExtensionLibraries that gates it, -1 for none.
type ExtensionFunction struct {
	ExtensionFunctionName      opcodetable.CXBuiltinName
	ExtensionFunctionNameBytes []byte
	ExtensionFunctionLibrary   int
	ExtensionFunctionInputs    []ExtensionParameter
	ExtensionFunctionOutputs   []ExtensionParameter
	ExtensionFunctionRun       OpcodeGoFunction
	ExtensionFunctionVmRun     ExtensionVmFunction
	// ExtensionFunctionProgramsConcurrent marks a function of a library that
	// keeps its state per program, so its programs take no turns.
	ExtensionFunctionProgramsConcurrent bool
}

// ExtensionFunctionOf returns the registered function code names, nil when
// code is not one.
func ExtensionFunctionOf(code int) *ExtensionFunction {
	index := code - ExtensionFunctionCodeFirst
	if index < 0 || index >= len(ExtensionFunctions) {
		return nil
	}
	return &ExtensionFunctions[index]
}
