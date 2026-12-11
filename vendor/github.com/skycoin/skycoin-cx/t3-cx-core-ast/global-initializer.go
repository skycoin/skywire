package ast

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// GlobalInitializer is the run of SysInitExpressions that initializes one global,
// which the init function orders by dependency, as Go does
// (https://go.dev/ref/spec#Package_initialization).
type GlobalInitializer struct {
	GlobalInitializerPackage CXPackageIndex
	GlobalInitializerName    stringpool.StringGid
	GlobalInitializerStart   int
	GlobalInitializerEnd     int
	// GlobalInitializerOthers are the other globals the run initializes, as b
	// of var a, b = f().
	GlobalInitializerOthers []stringpool.StringGid
}
