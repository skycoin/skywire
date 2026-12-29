package gc

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// RootFrame is a live frame, its frame pointer and the roots of its
// function.
type RootFrame struct {
	RootFramePointer valuetypes.Pointer
	RootFrameRoots   []Root
}
