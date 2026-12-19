package ast

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// GlobalConstantKey names a global that a const declares, by its package and
// name.
type GlobalConstantKey struct {
	GlobalConstantKeyPackage CXPackageIndex
	GlobalConstantKeyName    stringpool.StringGid
}
