package ast

import stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"

// CXProgramImportScoped is an import into scope of #487. Package
// ImportScopedPackage may name the members of package ImportScopedSource
// without the package name, in the file ImportScopedFile only when
// ImportScopedFileScope is set. ImportScopedNames lists the members it
// imports, and nil imports every member.
type CXProgramImportScoped struct {
	ImportScopedPackage   stringpool.StringGid
	ImportScopedSource    stringpool.StringGid
	ImportScopedFile      SourceFileGid
	ImportScopedFileScope bool
	ImportScopedNames     []CXProgramImportScopedName
	ImportScopedPosition  CXProgramImportPosition
}
