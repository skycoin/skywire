package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// CXFunctionSlot is a local of a function that holds a pointer, slice or str,
// with its declared type. The GC walks it as a root by its Type.
type CXFunctionSlot struct {
	// CXFunctionSlotOffset is the offset of the local, flagged when it escaped.
	CXFunctionSlotOffset valuetypes.Pointer
	// CXFunctionSlotLengths are the lengths of the arrays and slices of the
	// local, outermost first, as CXArgument.Lengths.
	CXFunctionSlotLengths []valuetypes.Pointer
	// CXFunctionSlotType is the base type of the local, types.STR for a str.
	CXFunctionSlotType valuetypes.Code
	// CXFunctionSlotSpecifiers are the declaration specifiers of the local.
	CXFunctionSlotSpecifiers []int
	// CXFunctionSlotStruct is the struct the local is made of, or nil.
	CXFunctionSlotStruct *CXStruct
}
