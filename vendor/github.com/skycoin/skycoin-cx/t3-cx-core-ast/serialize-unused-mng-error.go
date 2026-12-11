package ast

import (
	"fmt"

	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
)

// serializeUnusedMngError is a manager the serialized form does not carry
// that holds objects, as its type tag. Error builds the text when it is
// printed (#412).
type serializeUnusedMngError struct {
	serializeUnusedMngErrorTypeTag objmodel.TypeTag
}

func (unused serializeUnusedMngError) Error() string {
	return fmt.Sprintf("cannot serialize the program: %sMng holds objects and the serialized form does not carry them yet", objmodel.GidTypeTagNameTable[unused.serializeUnusedMngErrorTypeTag])
}
