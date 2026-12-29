package parsing

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
)

// hostAbiGlobalDeclare declares cx_host_abi.buffer_memory once one of packages
// imports the package, so no other program pays for its memory.
func hostAbiGlobalDeclare(prgrm *ast.CXProgram, packages []*ast.CXPackage) {
	packageName, found := prgrm.CXProgramNameFind(hostabi.PackageNameText)
	if !found {
		return
	}
	imported := false
	for _, pkg := range packages {
		if _, imports := pkg.Imports[packageName]; imports {
			imported = true
		}
	}
	hostAbiPackage, err := prgrm.PackageGet(packageName)
	if !imported || err != nil {
		return
	}
	globalName := prgrm.CXProgramNameIntern(hostabi.BufferMemoryNameText)
	if _, err := hostAbiPackage.GlobalGet(prgrm, globalName); err == nil {
		return
	}
	_, declarator := ast.ArgumentMake(prgrm, globalName, ast.SourceFileGidNil, -1)
	declarator.TypeSet(valuetypes.UNDEFINED)
	declarator.Package = ast.CXPackageIndex(hostAbiPackage.Index)
	_, specifiers := ast.ArgumentMake(prgrm, globalName, ast.SourceFileGidNil, -1)
	specifiers.TypeSet(valuetypes.UI8)
	specifiers = astbuild.DeclarationSpecifiers(specifiers, []valuetypes.Pointer{0}, opcodetable.DeclarationBasic)
	specifiers = astbuild.DeclarationSpecifiers(specifiers, []valuetypes.Pointer{hostabi.BufferMemorySizeBytes}, opcodetable.DeclarationArray)
	astbuild.GlobalInPackageDeclare(prgrm, hostAbiPackage, declarator, specifiers, nil, false)
}
