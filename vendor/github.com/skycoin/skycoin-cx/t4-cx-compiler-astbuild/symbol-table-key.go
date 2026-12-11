package astbuild

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// SymbolTableKey names a symbol of a scope by its package name and its name.
type SymbolTableKey struct {
	SymbolTableKeyPackage stringpool.StringGid
	SymbolTableKeyName    stringpool.StringGid
}
