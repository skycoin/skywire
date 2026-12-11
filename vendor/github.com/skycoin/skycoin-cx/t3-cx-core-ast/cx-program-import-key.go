package ast

import stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"

// CXProgramImportKey names the import of package ImportName by package
// ImportPackage.
type CXProgramImportKey struct {
	ImportPackage stringpool.StringGid
	ImportName    stringpool.StringGid
}
