package ast

import "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"

type CXTypeSignature_Array struct {
	// if atomic type, Meta is the atomic type
	// if struct array or slice type, Meta
	//  is CXTypeSignature_Struct id
	Meta int

	// length of the array
	// 1-dimensional array [x]
	// 2-dimensional array [x y]
	// 3-dimensional array [x y z]
	// VIOLATION VMSIZE-014: a slice read for every array and slice operand, #418.
	Lengths []valuetypes.Pointer

	// Index of the element which
	// we want to access.
	// VIOLATION VMSIZE-015: a slice read for every array and slice operand, #418.
	Indexes []CXTypeSignatureIndex
}
