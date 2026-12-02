//go:build nocxos

package fileopcodes

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// PackageRegister links nothing in a cx built with nocxos.
func PackageRegister(prgrm *ast.CXProgram) {}

// ConstantsInit registers nothing in a cx built with nocxos.
func ConstantsInit(constantAdd func(code int, name string, value int32)) {}

// LibraryOsprocRegister links nothing in a cx built with nocxos.
func LibraryOsprocRegister(prgrm *ast.CXProgram) {}
