// Package data pkg/cxo/data/cxds.go c2-net-cxo
package data

import (
	"github.com/skycoin/skycoin/src/cipher"
)

// IterateObjectsFunc iterates over CXDS objects. Its arguments are read only.
type IterateObjectsFunc func(key cipher.SHA256, rc uint32, val []byte) error

// IterateObjectsDelFunc iterates over objects and chooses which to delete. Its arguments
// are read only.
type IterateObjectsDelFunc func(
	key cipher.SHA256,
	rc uint32,
	val []byte,
) (
	del bool,
	err error,
)

// CXDS is a key-value store (key to rc and value) with reference counts. It keeps rc==0
// entries, so the user must remove them, and returns ErrNotFound for missing keys.
type CXDS interface {

	// Get returns the value and adds inc to its rc (zero leaves it). A missing key returns
	// data.ErrNotFound.
	Get(key cipher.SHA256, inc int) (val []byte, rc uint32, err error)

	// Set stores the value and raises rc by inc. It panics if inc is zero or negative.
	Set(key cipher.SHA256, val []byte, inc int) (rc uint32, err error)

	// Inc adds inc to rc and returns it. With zero it only checks presence, returning
	// ErrNotFound if missing.
	Inc(key cipher.SHA256, inc int) (rc uint32, err error)

	// Iterate all keys in CXDS. The rc is refs count.
	// Use ErrStopIteration to stop an iteration.
	Iterate(iterateFunc IterateObjectsFunc) (err error)

	// IterateDel used to remove objects
	IterateDel(iterateFunc IterateObjectsDelFunc) (err error)

	// Del removes the object unconditionally, without error if it does not exist.
	Del(key cipher.SHA256) (err error)

	// RunBatch runs fn's calls in one transaction, committed on nil and rolled back on error.
	// The handle is invalid after fn returns. Stores without transactions pass through.
	RunBatch(fn func(scoped CXDS) error) (err error)

	// Stat

	// Amount of objects
	Amount() (all, used int)
	// Volume of objects
	Volume() (all, used int)

	// Close

	// Close the CXDS
	Close() (err error)
}
