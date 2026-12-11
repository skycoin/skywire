package astbuild

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// importScopedShorthand is a name the parser read as pkg.name because an
// import into scope brings it in, at its position.
type importScopedShorthand struct {
	shorthandName stringpool.StringGid
	line          int
	column        int
}
