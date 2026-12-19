package ast

import stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"

// CXProgramImportScopedName is one name an import into scope lists, at its
// position.
type CXProgramImportScopedName struct {
	ImportScopedNameText     stringpool.StringGid
	ImportScopedNamePosition CXProgramImportPosition
}
