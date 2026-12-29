package gc

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// Visit is a pointer the mark has yet to follow, and its Type.
type Visit struct {
	VisitAddress valuetypes.Pointer
	VisitType    *Type
}
