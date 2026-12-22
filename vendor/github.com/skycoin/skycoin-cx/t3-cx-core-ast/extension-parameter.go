package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// ExtensionParameter is one input or output of a registered function, an
// atomic type, a slice of one, a struct of a registered package or a
// function type.
type ExtensionParameter struct {
	ExtensionParameterForm opcodetable.OpcodeParameterForm
	// ExtensionParameterSliceDepth is how many slices deep a slice is, 2 for
	// a [][]ui8, and 0 for an atomic type or a struct.
	ExtensionParameterSliceDepth    int
	ExtensionParameterType          valuetypes.Code
	ExtensionParameterStructPackage syspackages.PackageName
	ExtensionParameterStructType    opcodetable.CXStructName
	ExtensionParameterName          opcodetable.CXParameterName
	// ExtensionParameterFunctionInputs and ExtensionParameterFunctionOutputs are
	// the signature of a function type, func(i32)(bool) (skycoin-cx#895).
	ExtensionParameterFunctionInputs  []ExtensionParameter
	ExtensionParameterFunctionOutputs []ExtensionParameter
}
