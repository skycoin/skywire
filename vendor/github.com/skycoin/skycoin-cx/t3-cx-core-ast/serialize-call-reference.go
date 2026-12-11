package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// ----------------------------------------------------------------
//                     Program section

// serializeCallReference is a call stack entry whose operator is a function
// index, resolved once every section is read.
type serializeCallReference struct {
	serializeCallReferenceOperator     int64
	serializeCallReferenceLine         int
	serializeCallReferenceFramePointer valuetypes.Pointer
}
