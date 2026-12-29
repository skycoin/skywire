package parsing

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	astbuild "github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	fullparsing "github.com/skycoin/skycoin-cx/t5-cx-compiler-fullparsing" // thin: only Identifiers; no depth gain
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

// globalDeferredReferenceKey is the key of the global that reference names in
// file of pkg: one of an imported package, of pkg or of an import into scope.
func globalDeferredReferenceKey(prgrm *ast.CXProgram, pkg *ast.CXPackage, file ast.SourceFileGid, reference fullparsing.IdentifierReference) globalDeferredKey {
	nameGid := prgrm.CXProgramNameIntern(reference.IdentifierReferenceName)
	source := pkg
	if reference.IdentifierReferenceQualifier != "" {
		imported, found := pkg.Imports[prgrm.CXProgramNameIntern(reference.IdentifierReferenceQualifier)]
		if !found {
			// The qualifier is a variable, and the name one of its fields.
			return globalDeferredKey{globalDeferredKeyPackage: -1}
		}
		return globalDeferredKey{imported, nameGid}
	}
	if scoped := astbuild.ImportScopedSource(prgrm, pkg, file, nameGid); scoped != nil {
		source = scoped
	}
	return globalDeferredKey{ast.CXPackageIndex(source.Index), nameGid}
}
