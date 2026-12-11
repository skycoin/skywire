package gc

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// TypeField is a field of a struct that holds references.
type TypeField struct {
	TypeFieldOffset valuetypes.Pointer
	TypeFieldType   *Type
}
