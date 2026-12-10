//go:build nocxos

package fileopcodes

import (
	opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// PackageRegister links nothing in a cx built with nocxos.
func PackageRegister(prgrm *ast.CXProgram) {}

// ConstantsInit registers nothing in a cx built with nocxos.
func ConstantsInit(constantAdd func(code int, constantName opcodetable.CXBuiltinName, constantI32 int32)) {
}

// LibraryOsprocRegister links nothing in a cx built with nocxos.
func LibraryOsprocRegister(prgrm *ast.CXProgram) {}
