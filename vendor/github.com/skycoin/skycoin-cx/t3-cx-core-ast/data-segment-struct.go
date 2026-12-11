package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

type DataSegmentStruct struct {
	SizeBytes valuetypes.Pointer // This field stores the size of a CX program's data segment size
	StartsAt  valuetypes.Pointer // Offset at which the data segment starts in a CX program's memory
}
