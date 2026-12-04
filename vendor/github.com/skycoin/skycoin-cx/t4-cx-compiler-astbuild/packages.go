package astbuild

import (
	syspackages "github.com/skycoin/skycoin-cx/t0-cx-core-syspackages" // thin: only CheckImport, GuiPackage, IsDefaultPackage; no depth gain
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// PackageDeclare() switches the current package in the program.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and arrays of the program.
//	pkgName - name of the package to declare.
func PackageDeclare(prgrm *ast.CXProgram, pkgName ast.CXNameText) {
	pkgNameGid := prgrm.CXProgramNameIntern(pkgName)
	// Add a new package to the program if it's not previously defined.
	if _, err := prgrm.PackageGet(pkgNameGid); err != nil {
		// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
		// Now a constructor call, site S1088.
		pkg := ast.PackageMake(pkgNameGid)
		// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
		// Now an arena insert, site S1089.
		prgrm.PackageAdd(pkg)
	}

	_, err := prgrm.SelectPackage(pkgNameGid)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
}

// ImportDeclare()
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and arrays of the program.
//	impName - name of the import to declare.
//	currentFile - the current cx source code file.
//	lineNo - the current line number from the source code.
func ImportDeclare(prgrm *ast.CXProgram, impName syspackages.PackageImportPathText, currentFile ast.SourceFileGid, lineNo int) {
	ImportDeclareAt(prgrm, impName, currentFile, lineNo, prgrm.CXProgramCompileErrorColumn(currentFile, lineNo))
}

// ImportDeclareAt is ImportDeclare of the path at column, which a local
// named like the package reports as the import it shadows (#486).
func ImportDeclareAt(prgrm *ast.CXProgram, impName syspackages.PackageImportPathText, currentFile ast.SourceFileGid, lineNo int, column int) {
	// Make sure we are inside a package
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		// FIXME: Should give a relevant error message
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	if err := syspackages.ImportCheck(impName); err != nil {
		prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeText, currentFile, lineNo, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, err.Error())})
		return
	}
	if len(impName) > len(syspackages.SysPrefix) && impName[:len(syspackages.SysPrefix)] == syspackages.SysPrefix && syspackages.GuiPackage(syspackages.PackageName(impName[len(syspackages.SysPrefix):])) && !syspackages.GuiBuild {
		prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeImportGuiBuildMissing, currentFile, lineNo, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, impName)})
		return
	}

	ident := importPathLastElement(impName)

	identGid := prgrm.CXProgramNameIntern(ident)
	prgrm.CXProgramImportPositionAdd(pkg.NameGid, identGid, ast.CXProgramImportPosition{ImportFile: currentFile, ImportLine: lineNo, ImportColumn: column})

	// If the package is already imported, then there is nothing more to be done.
	if _, err := pkg.ImportGet(prgrm, identGid); err == nil {
		return
	}

	// If the package is already defined in the program, just add it to
	// the importing package.
	if imp, err := prgrm.PackageGet(identGid); err == nil {
		pkg.ImportAdd(prgrm, imp)
		return
	}

	// All packages are read during the first pass of the compilation.  So
	// if we get here during the 2nd pass, it's either a core package or
	// something is panic-level wrong.
	if syspackages.PackageDefault(syspackages.PackageName(ident)) {
		// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
		// Now a constructor call, site S1090.
		imp := ast.PackageMake(identGid)
		// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
		// Now an arena insert, site S1091.
		impIdx := prgrm.PackageAdd(imp)
		// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
		// Now an arena getter, site S1092.
		newImp, err := prgrm.PackageFromArrayGet(impIdx)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}
		pkg.ImportAdd(prgrm, newImp)

		prgrm.CurrentPackage = ast.CXPackageIndex(pkg.Index)
	} else {
		// A damaged import path, such as one a lexer error cut short.
		if !prgrm.CXProgramImportFailed(identGid) {
			prgrm.CXProgramImportFailedAdd(identGid)
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeImportFailed, currentFile, lineNo, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, impName), ast.CompileErrorOperandIntern(prgrm, "package not loaded")})
		}
	}
}

// importPathLastElement returns the package name an import path declares,
// the part after its last slash.
func importPathLastElement(path syspackages.PackageImportPathText) ast.CXNameText {
	for index := len(path) - 1; index >= 0; index-- {
		if path[index] == '/' {
			return ast.CXNameText(path[index+1:])
		}
	}
	return ast.CXNameText(path)
}
