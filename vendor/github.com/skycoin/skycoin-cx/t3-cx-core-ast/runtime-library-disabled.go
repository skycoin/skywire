package ast

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// RuntimeLibraryDisabled is the panic value of a call into a system library
// the run did not enable, the library number. Error builds the message the
// runtime error prints, after the run (#412).
type RuntimeLibraryDisabled struct {
	RuntimeLibraryDisabledLibrary int
}

func (disabled RuntimeLibraryDisabled) Error() string {
	return string(RuntimeLibraryDisabledText(disabled.RuntimeLibraryDisabledLibrary))
}

// RuntimeLibraryDisabledText describes a call into the disabled library
// number.
func RuntimeLibraryDisabledText(library int) RuntimeErrorDescriptionText {
	libraryName := opcodetable.LibraryNameOf(library)
	return RuntimeErrorDescriptionText("library " + libraryName + " is not enabled, enable it with --enable=" + libraryName)
}
