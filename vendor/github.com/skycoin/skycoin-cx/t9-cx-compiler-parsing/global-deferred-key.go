package parsing

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// globalDeferredKey names a global of a package.
type globalDeferredKey struct {
	globalDeferredKeyPackage ast.CXPackageIndex
	globalDeferredKeyName    stringpool.StringGid
}

// globalDeferredKeyOf is the key of the global of deferred.
func globalDeferredKeyOf(prgrm *ast.CXProgram, deferred *ast.GlobalDeferred) globalDeferredKey {
	declarator := prgrm.CXArgGet(deferred.GlobalDeferredDeclarator)
	return globalDeferredKey{deferred.GlobalDeferredPackage, declarator.NameGid}
}
