package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// ExtensionParameter is one input or output of a registered function, an
// atomic type, a slice of one, or a struct of a registered package.
type ExtensionParameter struct {
	ExtensionParameterForm          opcodetable.OpcodeParameterForm
	ExtensionParameterType          valuetypes.Code
	ExtensionParameterStructPackage syspackages.PackageName
	ExtensionParameterStructType    opcodetable.CXStructName
	ExtensionParameterName          opcodetable.CXParameterName
}
