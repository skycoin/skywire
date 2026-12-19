package ast

import (
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// RuntimeOutOfMemory is the panic value of an allocation of
// RuntimeOutOfMemoryRequest bytes that does not fit the heap cap. Its
// message is what the runtime error prints.
type RuntimeOutOfMemory struct {
	RuntimeOutOfMemoryRequest uint64
	// RuntimeOutOfMemoryTaken is the heap pointer, garbage included, as the
	// collector runs only between two steps.
	RuntimeOutOfMemoryTaken valuetypes.Pointer
	RuntimeOutOfMemoryCap   valuetypes.Pointer
}

func (outOfMemory RuntimeOutOfMemory) Error() string {
	return "out of memory: " + strconv.FormatUint(outOfMemory.RuntimeOutOfMemoryRequest, 10) + " bytes requested with " +
		strconv.FormatUint(uint64(outOfMemory.RuntimeOutOfMemoryTaken), 10) + " taken do not fit the heap cap of " +
		strconv.FormatUint(uint64(outOfMemory.RuntimeOutOfMemoryCap), 10) + " bytes, raise it with -heap-max"
}
