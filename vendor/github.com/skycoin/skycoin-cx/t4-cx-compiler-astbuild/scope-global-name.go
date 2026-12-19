package astbuild

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// ScopeGlobalName is one name of a global statement, `counter` or
// `config.Limit`, at its position. Package is StringGidNil for the own
// package.
type ScopeGlobalName struct {
	Package    stringpool.StringGid
	GlobalName stringpool.StringGid
	Line       int
	Column     int
}
