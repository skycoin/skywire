package astbuild

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// Escape analysis runs on the parsed body, before symbols resolve, and moves
// a local whose address outlives the call to the heap. LanguageGuide.md lists the rules.

// escapeKey names a location the analysis follows. A pointee key stands for
// whatever a pointer input of the function points to.
type escapeKey struct {
	escapeKeyName    stringpool.StringGid
	escapeKeyPointee bool
}

// escapeKeyUnknown stands for memory the analysis does not follow, such as
// the heap, globals and what a call returns.
func escapeKeyUnknown() escapeKey {
	return escapeKey{escapeKeyName: stringpool.StringGidNil, escapeKeyPointee: true}
}
