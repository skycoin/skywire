package astbuild

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// escapeSlot is the frame slot of an escaped local, a root for the GC.
type escapeSlot struct {
	escapeSlotName   stringpool.StringGid
	escapeSlotOffset valuetypes.Pointer
}
