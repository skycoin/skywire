package gostd

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// errorOutput writes the text of err to output, "" when err is nil.
// VIOLATION STRHOT-378: B, a bound Go function gives its failure only as an error, whose text is copied into the str output, #412.
func errorOutput(prgrm *ast.CXProgram, output *ast.CXValue, err error) {
	if err == nil {
		output.StrBytesSet(prgrm, nil)
		return
	}
	output.StrBytesSet(prgrm, []byte(err.Error()))
}

// anyHeldI32 is the CX i32 an any of a package line with any=i32 holds, 0
// for nil, as the Value of a list.Element made by new.
func anyHeldI32(heldAny any) int32 {
	held, _ := heldAny.(int32)
	return held
}
