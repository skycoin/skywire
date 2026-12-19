package opcodetable

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
)

// OpcodeParameterStruct is a struct type an opcode takes or returns, with the
// name the parameter has.
type OpcodeParameterStruct struct {
	OpcodeParameterStructPackage syspackages.PackageName
	OpcodeParameterStructType    CXStructName
	OpcodeParameterStructName    CXParameterName
}
