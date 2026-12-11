package llvm

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// debugTypeKey is a variable type of the metadata, its type code, the type
// name of a type that is not scalar and its size.
type debugTypeKey struct {
	debugTypeKeyCode      valuetypes.Code
	debugTypeKeyName      ir.ImageNameText
	debugTypeKeySizeBytes uint32
}
