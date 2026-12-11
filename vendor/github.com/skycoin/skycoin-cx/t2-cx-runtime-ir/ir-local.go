package ir

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// Local is one variable of a function frame, an input, an output or a
// declared variable, LocalSizeBytes bytes at LocalOffset from the frame pointer.
// LocalName and LocalTypeName index ImageLocalNames. LocalType is the
// types.Code of a scalar variable and types.UNDEFINED for any other. A
// compiler that keeps variables in registers takes their extent from here,
// and a debugger their names and types.
type Local struct {
	LocalOffset    uint32
	LocalSizeBytes uint32
	LocalName      uint32
	LocalTypeName  uint32
	LocalType      valuetypes.Code
}
