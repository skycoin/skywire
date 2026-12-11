package ast

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// CXPackageMethodKey names a method by the name of its receiver struct and
// its own name.
type CXPackageMethodKey struct {
	CXPackageMethodKeyStruct stringpool.StringGid
	CXPackageMethodKeyMethod stringpool.StringGid
}
