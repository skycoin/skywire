package astbuild

import (
	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// shortDeclarationType is the type of the value of x := v.
type shortDeclarationType struct {
	typeCode, pointerTargetType valuetypes.Code
	sizeBytes                   valuetypes.Pointer
	specs                       []int
	lengths                     []valuetypes.Pointer
	structType                  *ast.CXStruct
}

// shortDeclarationTypeOf returns the type of arg.
func shortDeclarationTypeOf(arg *ast.CXArgument) shortDeclarationType {
	return shortDeclarationType{
		typeCode:          arg.Type,
		pointerTargetType: arg.PointerTargetType,
		sizeBytes:         arg.SizeBytes,
		specs:             arg.DeclarationSpecifiers,
		lengths:           arg.Lengths,
		structType:        arg.StructType,
	}
}
