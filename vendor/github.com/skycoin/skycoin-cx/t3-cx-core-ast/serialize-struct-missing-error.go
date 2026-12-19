package ast

import (
	"fmt"
)

// serializeStructMissingError is a struct that is referenced but is not in
// CXStructs, as its name viewed from the string pool. Error builds the text
// when it is printed (#412).
type serializeStructMissingError struct {
	serializeStructMissingErrorName []byte
}

func (missing serializeStructMissingError) Error() string {
	return fmt.Sprintf("cannot serialize the program: struct %q is referenced but is not in CXStructs", string(missing.serializeStructMissingErrorName))
}
