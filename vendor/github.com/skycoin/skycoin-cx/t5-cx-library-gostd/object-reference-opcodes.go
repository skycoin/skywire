package gostd

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// opObjectReferenceRelease is ReferenceRelease(reference i32) of each
// package with object references. It frees the object of any of them.
func opObjectReferenceRelease(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	objectReferenceRelease(prgrm, inputs[0].I32Get(prgrm))
}

// opObjectReferenceCount is ReferenceCount() (count i32), the objects the
// program holds references to.
func opObjectReferenceCount(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, objectReferenceCount(prgrm))
}
