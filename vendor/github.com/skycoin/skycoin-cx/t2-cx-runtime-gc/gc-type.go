package gc

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// Type describes where a value holds pointers, slices and strs. A nil
// *Type holds none.
type Type struct {
	TypeKind Kind
	// TypeElement is the pointee, slice element or array element, nil when
	// it holds no references.
	TypeElement *Type
	// TypeElementSizeBytes is the size of a slice or array element.
	TypeElementSizeBytes valuetypes.Pointer
	// TypeElementCount is the length of an array.
	TypeElementCount valuetypes.Pointer
	// TypeFields are the fields of a struct that hold references.
	TypeFields []TypeField
	// TypeIndex is the position of a pointer or slice type in
	// StateTypes plus one, set by StateTypeAdd. 0 is not added.
	TypeIndex valuetypes.Pointer
}
