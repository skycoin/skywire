package ast

import stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"

type CXAtomicOperator struct {
	// OBJMODEL: CXStructGid, phase 5 #337.
	// Now a pointer at rest, site S0087.
	// VIOLATION VMSIZE-002: a pointer the run follows for the inputs of every built-in and call, #418.
	Inputs *CXStruct
	// OBJMODEL: CXStructGid, phase 5 #337.
	// Now a pointer at rest, site S0088.
	// VIOLATION VMSIZE-003: a pointer the run follows for the outputs of every built-in and return, #418.
	Outputs *CXStruct
	Callee  CXFunctionGid

	EnclosingFunction CXFunctionGid
	Package           CXPackageIndex
	Label             stringpool.StringGid

	// used for jmp statements
	ThenDelta int
	ElseDelta int
}

// ThenDeltaReturn is the ThenDelta of a return, a jump past the last expression.
// Line + ThenDeltaReturn + 1 must fit a 32-bit int, so it is not MaxInt32.
const ThenDeltaReturn = 1 << 30
