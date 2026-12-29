package gc

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// Root is a value the collection starts from. A frame root has a frame
// offset, flagged with EscapeOffsetFlag when the local escaped, and a
// global root an address. RootInner is added after the frame address.
type Root struct {
	RootOffset valuetypes.Pointer
	RootInner  valuetypes.Pointer
	RootType   *Type
}
