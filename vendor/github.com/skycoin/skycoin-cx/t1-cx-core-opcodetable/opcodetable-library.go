package opcodetable

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
)

// Library is one row of LibraryTable. LibraryEnabledDefault enables the
// library unless --disable names it, and LibraryLinkedEveryCore links it into
// every cx build core with no cxcorelibrary tag.
type Library struct {
	LibraryCode            int
	LibraryName            syspackages.PackageLibraryName
	LibraryVersionAdded    int64
	LibraryEnabledDefault  bool
	LibraryLinkedEveryCore bool
}

// LibraryByName returns the library named libraryName.
func LibraryByName(libraryName syspackages.PackageLibraryName) (Library, bool) {
	for _, library := range LibraryTable {
		if library.LibraryName == libraryName {
			return library, true
		}
	}
	return Library{}, false
}

// LibraryNameOf returns the name of library libraryCode, "" when there is none.
func LibraryNameOf(libraryCode int) syspackages.PackageLibraryName {
	for _, library := range LibraryTable {
		if library.LibraryCode == libraryCode {
			return library.LibraryName
		}
	}
	return ""
}

// LibraryFunctionLiveByName returns the live function named builtinName of
// library.
func LibraryFunctionLiveByName(library int, builtinName CXBuiltinName) (LibraryFunctionLifecycle, bool) {
	for _, row := range LibraryFunctionLifecycleTable {
		if row.LibraryCode == library && row.BuiltinName == builtinName && row.VersionDeprecated == 0 {
			return row, true
		}
	}
	return LibraryFunctionLifecycle{}, false
}

// LibraryFunctionLiveByCode returns the live function functionCode of library.
func LibraryFunctionLiveByCode(library int, functionCode int) (LibraryFunctionLifecycle, bool) {
	for _, row := range LibraryFunctionLifecycleTable {
		if row.LibraryCode == library && row.FunctionCode == functionCode && row.VersionDeprecated == 0 {
			return row, true
		}
	}
	return LibraryFunctionLifecycle{}, false
}

// LibraryFunctionLiveNameBytes returns the name of the live function functionCode
// of library without building a string, nil when there is none. The caller
// must not write to it.
func LibraryFunctionLiveNameBytes(library int, functionCode int) []byte {
	for i := range LibraryFunctionLifecycleTable {
		row := &LibraryFunctionLifecycleTable[i]
		if row.LibraryCode == library && row.FunctionCode == functionCode && row.VersionDeprecated == 0 {
			return libraryFunctionLifecycleNames[i]
		}
	}
	return nil
}

// LibraryLinkedEveryCoreOf reports whether every cx build core links library
// libraryCode, so no core is named after it.
func LibraryLinkedEveryCoreOf(libraryCode int) bool {
	return libraryCode > 0 && libraryCode < LibraryCount && LibraryTable[libraryCode-1].LibraryLinkedEveryCore
}
