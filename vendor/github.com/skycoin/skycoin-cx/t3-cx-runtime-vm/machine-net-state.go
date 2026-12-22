//go:build !cxcore || cxcorelibrarynet

package vm

import (
	"github.com/skycoin/skycoin-cx/t1-cx-library-networkbatch"
)

// MachineNetState is the net runtime of one program run.
type MachineNetState = networkbatch.NetState
