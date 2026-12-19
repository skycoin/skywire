package astbuild

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// escapeParam is an input of a function: its name and the specifiers and
// signature that rename it.
type escapeParam struct {
	escapeParamName      stringpool.StringGid
	escapeParamArgument  *ast.CXArgument
	escapeParamSignature *ast.CXTypeSignature
}

// escapeParamSpecifiers returns the declaration specifiers of an input.
func escapeParamSpecifiers(prgrm *ast.CXProgram, param escapeParam) []int {
	if param.escapeParamArgument != nil {
		return param.escapeParamArgument.DeclarationSpecifiers
	}
	return escapeSignatureSpecifiers(prgrm, param.escapeParamSignature)
}
