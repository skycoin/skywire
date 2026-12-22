package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
)

// ExtensionLibrary is a library of registered functions that reach the host,
// so a run calls them only when --enable names it.
type ExtensionLibrary struct {
	ExtensionLibraryName    syspackages.PackageLibraryName
	ExtensionLibraryEnabled bool
}

// ExtensionLibraryByName returns the row of the registered library named
// libraryName in ExtensionLibraries, -1 when none is.
func ExtensionLibraryByName(libraryName syspackages.PackageLibraryName) int {
	for index := range ExtensionLibraries {
		if ExtensionLibraries[index].ExtensionLibraryName == libraryName {
			return index
		}
	}
	return -1
}

// ProgramExtensionLibrariesCopy gives prgrm the libraries --enable and
// --disable left enabled in ExtensionLibraries, which the flags of the next
// program change while prgrm runs.
func (prgrm *CXProgram) ProgramExtensionLibrariesCopy() {
	prgrm.ProgramExtensionLibrariesEnabled = make([]bool, len(ExtensionLibraries))
	for library := range ExtensionLibraries {
		prgrm.ProgramExtensionLibrariesEnabled[library] = ExtensionLibraries[library].ExtensionLibraryEnabled
	}
}
