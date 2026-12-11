package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// AffordanceValue is an aff value, types.AffSize bytes of program memory,
// four little endian i32 in field order. Indexes are -1 when unused.
type AffordanceValue struct {
	AffordanceValueKind     AffordanceKind
	AffordanceValuePackage  CXPackageIndex
	AffordanceValueTarget   int32
	AffordanceValueVariable CXTypeSignatureIndex
}

// AffordanceValueWrite writes value at offset of memory.
func AffordanceValueWrite(memory []byte, offset valuetypes.Pointer, affordance AffordanceValue) {
	valuetypes.I32Write(memory, offset, int32(affordance.AffordanceValueKind))
	valuetypes.I32Write(memory, offset+4, int32(affordance.AffordanceValuePackage))
	valuetypes.I32Write(memory, offset+8, affordance.AffordanceValueTarget)
	valuetypes.I32Write(memory, offset+12, int32(affordance.AffordanceValueVariable))
}

// AffordanceValueRead reads the aff value at offset of memory.
func AffordanceValueRead(memory []byte, offset valuetypes.Pointer) AffordanceValue {
	return AffordanceValue{
		AffordanceValueKind:     AffordanceKind(valuetypes.I32Read(memory, offset)),
		AffordanceValuePackage:  CXPackageIndex(valuetypes.I32Read(memory, offset+4)),
		AffordanceValueTarget:   valuetypes.I32Read(memory, offset+8),
		AffordanceValueVariable: CXTypeSignatureIndex(valuetypes.I32Read(memory, offset+12)),
	}
}
