// Package skyobject pkg/cxo/skyobject/errors.go c2-net-cxo
package skyobject

import (
	"errors"

	"github.com/skycoin/skycoin/src/cipher"
)

// common errors
var (
	ErrObjectIsTooLarge = errors.New("object is too large (see MaxObjectSize)")
	ErrTerminated       = errors.New("terminated")
	ErrBlankRegistryRef = errors.New("blank registry reference")
)

// ObjectIsTooLargeError means an object exceeds the max size. It holds the object's hash.
type ObjectIsTooLargeError struct {
	hash cipher.SHA256
}

// Hash of the large object
func (o *ObjectIsTooLargeError) Hash() cipher.SHA256 {
	return o.hash
}

// Error implements error interface
func (o *ObjectIsTooLargeError) Error() string {
	return "object is too large: " + o.Hash().Hex()[:7]
}
