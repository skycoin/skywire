package gostd

import (
	"strconv"
)

// ObjectReferenceInvalid is the runtime error of a reference that names no
// Go object: 0, a negative number, one never given, or one released.
type ObjectReferenceInvalid struct {
	InvalidReference int32
}

func (fault ObjectReferenceInvalid) Error() string {
	return "Go object reference " + strconv.Itoa(int(fault.InvalidReference)) + " is released or was never made"
}
