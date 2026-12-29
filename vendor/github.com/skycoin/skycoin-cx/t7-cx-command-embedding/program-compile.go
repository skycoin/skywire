// Package embedding compiles CX programs inside a Go program that embeds CX,
// as many times as it likes, the way the cx command compiles its files.
package embedding

import (
	"errors"

	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-command-compilehost"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	"github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-library-netopcodes"
	printer "github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
	"github.com/skycoin/skycoin-cx/t5-cx-library-fileopcodes"
	"github.com/skycoin/skycoin-cx/t5-cx-library-graphics"
	"github.com/skycoin/skycoin-cx/t6-cx-compiler-parsing"
	"github.com/skycoin/skycoin-cx/t6-cx-library-registry"
)

// LibrariesPrepare adds the constants of the libraries and gives sys/compiler
// its Compiler. A host calls it once before its first compile, and calling it
// again changes nothing.
func LibrariesPrepare() {
	astbuild.ConstantsInit()
	fileopcodes.ConstantsInit(astbuild.ConstI32Add)
	netopcodes.ConstantsInit(astbuild.ConstI32Add)
	graphics.ConstantsInit(astbuild.ConstI32Add)
	compileropcodes.LibraryCompilerSet(Compiler{})
}

// ProgramNew is a program with the native packages, as cx makes it before it
// parses. The host sets its ProgramLibrariesEnabled, see LibrariesDefault,
// and ProgramOperationsEnabled before the compile.
func ProgramNew() *ast.CXProgram {
	prgrm := registry.ProgramMake()
	registry.PackagesRegister(prgrm)
	return prgrm
}

// LibrariesDefault marks the libraries a program may call when the host
// enables none, as cx without --enable.
func LibrariesDefault() (enabled [opcodetable.LibraryCount]bool) {
	for _, library := range opcodetable.LibraryTable {
		enabled[library.LibraryCode] = library.LibraryEnabledDefault
	}
	return enabled
}

// CompilerStateReset makes prgrm the program the compiler builds and clears
// what the compile before left in the compiler: the current file and line,
// the error flag, the heap offset, the temporary variables and the scopes.
// It gives prgrm the files and target of this computer where it has none.
func CompilerStateReset(prgrm *ast.CXProgram) {
	compilehost.CompileHostProvide(prgrm)
	astbuild.AST = prgrm
	astbuild.CurrentFile = ast.SourceFileGidNil
	astbuild.LineNo = 0
	astbuild.LineText = ""
	astbuild.TemporaryVariableCounter = 0
	astbuild.ScopeStateReset()
	prgrm.CxIrState.CompileErrorList.CompileErrorListFailed = false
	prgrm.Heap.GlobalsOffset = 0
}

// ProgramCompile compiles sources, named by fileNames, into prgrm with its
// *init, after CompilerStateReset. It returns the compile error lines as cx
// prints them, and parsing.ErrCompilation when there are errors.
func ProgramCompile(prgrm *ast.CXProgram, fileNames []ast.CXSourceFilePathText, sources []string) ([]string, error) {
	CompilerStateReset(prgrm)
	err := parsing.SourceStringsParseQuiet(sources, fileNames)
	if !SyntaxErrorsReported(prgrm, err) {
		if _, missing := prgrm.FunctionGet(prgrm.CxIrState.CxIrStateNameMain, prgrm.CxIrState.CxIrStateNameMain); missing != nil {
			MainPackageAdd(prgrm)
		}
		if initError := parsing.SysInitFunctionAdd(prgrm); initError != nil && err == nil {
			err = errors.Join(parsing.ErrCompilation, initError)
		}
		astbuild.LineNo = 0
	}
	if prgrm.CxIrState.CompileErrorList.CompileErrorListFailed && err == nil {
		err = parsing.ErrCompilation
	}
	return compileErrorTexts(prgrm), err
}

// compileErrorTexts returns the compile errors of prgrm as cx prints them.
func compileErrorTexts(prgrm *ast.CXProgram) []string {
	_, texts := printer.CompileErrorsCollect(prgrm)
	lines := make([]string, len(texts))
	for index, text := range texts {
		lines[index] = string(text)
	}
	return lines
}

// MainPackageAdd adds a main package with an empty main function to prgrm.
func MainPackageAdd(prgrm *ast.CXProgram) {
	// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
	// Now a constructor call, site S0058.
	mod := ast.PackageMake(prgrm.CxIrState.CxIrStateNameMain)
	// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
	// Now an arena insert, site S0059.
	modIdx := prgrm.PackageAdd(mod)
	// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
	// Now an arena getter, site S0060.
	modPkg := &prgrm.CXPackages[modIdx]
	_, fn := ast.FunctionMake(prgrm, prgrm.CxIrState.CxIrStateNameMain, astbuild.CurrentFile, astbuild.LineNo)
	modPkg.FunctionAdd(prgrm, fn)
}
