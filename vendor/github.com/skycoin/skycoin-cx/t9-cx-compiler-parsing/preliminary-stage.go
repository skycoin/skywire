package parsing

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	sourceargs "github.com/skycoin/skycoin-cx/t0-cx-compiler-sourceargs"
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages" // thin: only IsBuiltinImport; no depth gain
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-runtime-hostpath"
	"github.com/skycoin/skycoin-cx/t1-cx-runtime-profiling" // thin: only CleanupAndExit, StartProfile, StopProfile; no depth gain
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	"github.com/skycoin/skycoin-cx/t5-cx-compiler-partialparsing" // thin: only CurrentFile, Parse, Program; no depth gain
)

// preliminaryImportName matches an import and its path. The forms of #487,
// import . "p" and import file (a, b) "p", end in the path too. It is
// compiled once, as Preliminarystage runs for every package.
var preliminaryImportName = regexp.MustCompile(`(^|[\s])import\s+(?:[_a-zA-Z][_a-zA-Z0-9]*\s*)?(?:\.\s*|\([^)"]*\)\s*)?"([_a-zA-Z][_a-zA-Z0-9/-]*)"`)

// preliminarystage performs a first pass for the CX cxgo. Globals, packages and
// custom types are added to `cxpartialparsing.Program`.
// It returns the number of syntax errors and the packages the files declare.
func Preliminarystage(srcStrs []string, srcNames []ast.CXSourceFilePathText) (int, []*ast.CXPackage) {
	var prePkg *ast.CXPackage
	var packages []*ast.CXPackage
	parseErrors := 0

	reMultiCommentOpen := regexp.MustCompile(`/\*`)
	reMultiCommentClose := regexp.MustCompile(`\*/`)
	reComment := regexp.MustCompile("//")

	rePkg := regexp.MustCompile("package")
	rePkgName := regexp.MustCompile(`(^|[\s])package\s+([_a-zA-Z][_a-zA-Z0-9]*)`)
	reStrct := regexp.MustCompile("type")
	reStrctName := regexp.MustCompile(`(^|[\s])type\s+([_a-zA-Z][_a-zA-Z0-9]*)?\s`)

	reGlbl := regexp.MustCompile("var")
	reGlblName := regexp.MustCompile(`(^|[\s])var\s([_a-zA-Z][_a-zA-Z0-9]*)`)

	reBodyOpen := regexp.MustCompile("{")
	reBodyClose := regexp.MustCompile("}")

	reImp := regexp.MustCompile("import")

	profiling.ProfileStart("1. packages/structs")
	// 1. Identify all the packages and structs
	for srcI, sourceText := range srcStrs {
		astbuild.AST.CxIrState.CxIrStateMngGrowBoundary()
		srcName := srcNames[srcI]
		profiling.ProfileStart(profiling.ProfileStageName(srcName))

		reader := strings.NewReader(preliminarySourceStringsBlank(sourceText))
		scanner := bufio.NewScanner(reader)
		var commentedCode bool
		var lineno = 0
		for scanner.Scan() {
			line := scanner.Bytes()
			lineno++

			// Identify whether we are in a comment or not.
			commentLoc := reComment.FindIndex(line)
			multiCommentOpenLoc := reMultiCommentOpen.FindIndex(line)
			multiCommentCloseLoc := reMultiCommentClose.FindIndex(line)
			if commentedCode && multiCommentCloseLoc != nil {
				commentedCode = false
			}
			if commentedCode {
				continue
			}
			if multiCommentOpenLoc != nil && !commentedCode && multiCommentCloseLoc == nil {
				commentedCode = true
				continue
			}

			// At this point we know that we are *not* in a comment
			// 1-a. Identify all the packages
			if loc := rePkg.FindIndex(line); loc != nil {
				if (commentLoc != nil && commentLoc[0] < loc[0]) ||
					(multiCommentOpenLoc != nil && multiCommentOpenLoc[0] < loc[0]) ||
					(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] > loc[0]) {
					// then it's commented out
					continue
				}

				if match := rePkgName.FindStringSubmatch(string(line)); match != nil {
					if pkg, err := partialparsing.Program.PackageGet(partialparsing.Program.CXProgramNameIntern(ast.CXNameText(match[len(match)-1]))); err != nil {
						// then it hasn't been added
						// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
						// Now a constructor call, site S1620.
						newPkg := ast.PackageMake(partialparsing.Program.CXProgramNameIntern(ast.CXNameText(match[len(match)-1])))
						// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
						// Now an arena insert, site S1621.
						pkgIdx := partialparsing.Program.PackageAdd(newPkg)
						// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
						// Now an arena getter, site S1622.
						newPkg, err = partialparsing.Program.PackageFromArrayGet(pkgIdx)
						if err != nil {
							astbuild.CompileErrorStatementFailureAdd(partialparsing.Program, err)
							return 1, packages
						}
						prePkg = newPkg
					} else {
						prePkg = pkg
					}
					if !slices.Contains(packages, prePkg) {
						packages = append(packages, prePkg)
					}
				}
			}

			// 1-b. Identify all the structs
			if loc := reStrct.FindIndex(line); loc != nil {
				if (commentLoc != nil && commentLoc[0] < loc[0]) ||
					(multiCommentOpenLoc != nil && multiCommentOpenLoc[0] < loc[0]) ||
					(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] > loc[0]) {
					// then it's commented out
					continue
				}

				if match := reStrctName.FindStringSubmatch(string(line)); match != nil && prePkg != nil {
					// prePkg is nil before a package clause the pattern does not match, which the parser reports.
					if _, err := partialparsing.Program.StructGet(partialparsing.Program.CXProgramNameIntern(ast.CXNameText(match[len(match)-1])), prePkg.NameGid); err != nil {
						// then it hasn't been added
						// OBJMODEL: state.CXStructMng.CXStructAlloc(), phase 4 #336.
						// Now a constructor call, site S1623.
						strct := ast.StructMake(partialparsing.Program.CXProgramNameIntern(ast.CXNameText(match[len(match)-1])))
						prePkg.StructAdd(partialparsing.Program, strct)
					}
				}
			}
		}
		profiling.ProfileStop(profiling.ProfileStageName(srcName))
	} // for range srcStrs
	profiling.ProfileStop("1. packages/structs")

	profiling.ProfileStart("2. globals")
	// 2. Identify all global variables
	//    We also identify packages again, so we know to what
	//    package we're going to add the variable declaration to.
	for i, source := range srcStrs {
		astbuild.AST.CxIrState.CxIrStateMngGrowBoundary()
		profiling.ProfileStart(profiling.ProfileStageName(srcNames[i]))
		// inBlock needs to be 0 to guarantee that we're in the global scope
		var inBlock int
		var commentedCode bool

		var lineno int
		scanner := bufio.NewScanner(strings.NewReader(preliminarySourceStringsBlank(source)))
		sourceLines := strings.Split(source, "\n")
		for scanner.Scan() {
			line := scanner.Bytes()
			lineno++

			// we need to ignore function bodies
			// it'll also ignore struct declaration's bodies, but this doesn't matter
			commentLoc := reComment.FindIndex(line)

			multiCommentOpenLoc := reMultiCommentOpen.FindIndex(line)
			multiCommentCloseLoc := reMultiCommentClose.FindIndex(line)

			if commentedCode && multiCommentCloseLoc != nil {
				commentedCode = false
			}

			if commentedCode {
				continue
			}

			if multiCommentOpenLoc != nil && !commentedCode && multiCommentCloseLoc == nil {
				commentedCode = true
				// continue
			}

			// Identify all the package imports.
			if loc := reImp.FindIndex(line); loc != nil {
				if (commentLoc != nil && commentLoc[0] < loc[0]) ||
					(multiCommentOpenLoc != nil && multiCommentOpenLoc[0] < loc[0]) ||
					(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] > loc[0]) {
					// then it's commented out
					continue
				}

				// The path is a string, so it is read from the line before the blanking.
				sourceLine := []byte(sourceLines[lineno-1])
				if match := preliminaryImportName.FindSubmatchIndex(sourceLine); match != nil && bytes.HasPrefix(line[match[3]:], []byte("import")) {
					importPath := syspackages.PackageImportPathText(sourceLine[match[len(match)-2]:match[len(match)-1]])
					// Checking if the package of `importPath` already exists and if it's not a standard library package.
					if _, err := partialparsing.Program.PackageGet(preliminaryImportIdent(partialparsing.Program, importPath)); err != nil && !syspackages.ImportBuiltin(importPath) && !partialparsing.Program.CXProgramImportFailed(preliminaryImportIdent(partialparsing.Program, importPath)) {
						if partialparsing.Program.CxIrState.CxIrStateCompileTarget.CompileTargetSourcesClosed {
							// The host gave every file of the program, so CXPATH is never read.
							preliminaryImportFailed(partialparsing.Program, importPath, partialparsing.Program.CXProgramSourceFileIntern(srcNames[i]), lineno, match[len(match)-2], "the program is the files it was given, so every package it imports must be one of them")
							continue
						}
						importDirectoryText := filepath.Join(preliminarySourcePath(partialparsing.Program), string(importPath))
						sourceFiles, sourceCode, err := preliminaryImportSourceFilesOpen(importDirectoryText)
						if err != nil {
							// The column is the opening quote of the path.
							preliminaryImportFailed(partialparsing.Program, importPath, partialparsing.Program.CXProgramSourceFileIntern(srcNames[i]), lineno, match[len(match)-2], preliminaryImportReason(partialparsing.Program, importDirectoryText, err))
							continue
						}
						preliminaryImport(partialparsing.Program, importPath, sourceFiles, sourceCode)
					}
				}
			}

			// we search for packages at the same time, so we can know to what package to add the global
			if loc := rePkg.FindIndex(line); loc != nil {
				if (commentLoc != nil && commentLoc[0] < loc[0]) ||
					(multiCommentOpenLoc != nil && multiCommentOpenLoc[0] < loc[0]) ||
					(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] > loc[0]) {
					// then it's commented out
					continue
				}

				if match := rePkgName.FindStringSubmatch(string(line)); match != nil {
					if pkg, err := partialparsing.Program.PackageGet(partialparsing.Program.CXProgramNameIntern(ast.CXNameText(match[len(match)-1]))); err != nil {
						// then it hasn't been added
						// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
						// Now a constructor call, site S1624.
						prePkg = ast.PackageMake(partialparsing.Program.CXProgramNameIntern(ast.CXNameText(match[len(match)-1])))
						// OBJMODEL: state.CXPackageMng.CXPackageAlloc(), phase 4 #361.
						// Now an arena insert, site S1625.
						pkgIdx := partialparsing.Program.PackageAdd(prePkg)
						// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
						// Now an arena getter, site S1626.
						prePkg, err = partialparsing.Program.PackageFromArrayGet(pkgIdx)
						if err != nil {
							astbuild.CompileErrorStatementFailureAdd(partialparsing.Program, err)
							return 1, packages
						}
					} else {
						prePkg = pkg
					}
				}
			}

			// A var in a one line body, func f() { var s i32 }, is no global.
			inBlockLineStart := inBlock
			if locs := reBodyOpen.FindAllIndex(line, -1); locs != nil {
				for _, loc := range locs {
					if !(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] > loc[0]) {
						// then it's outside of a */, e.g. `*/ }`
						if (commentLoc == nil && multiCommentOpenLoc == nil && multiCommentCloseLoc == nil) ||
							(commentLoc != nil && commentLoc[0] > loc[0]) ||
							(multiCommentOpenLoc != nil && multiCommentOpenLoc[0] > loc[0]) ||
							(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] < loc[0]) {
							// then we have an uncommented opening bracket
							inBlock++
						}
					}
				}
			}
			if locs := reBodyClose.FindAllIndex(line, -1); locs != nil {
				for _, loc := range locs {
					if !(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] > loc[0]) {
						if (commentLoc == nil && multiCommentOpenLoc == nil && multiCommentCloseLoc == nil) ||
							(commentLoc != nil && commentLoc[0] > loc[0]) ||
							(multiCommentOpenLoc != nil && multiCommentOpenLoc[0] > loc[0]) ||
							(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] < loc[0]) {
							// then we have an uncommented closing bracket
							inBlock--
						}
					}
				}
			}

			// we could have this situation: {var local i32}
			// but we don't care about this, as the later passes will throw an error as it's invalid syntax

			if loc := rePkg.FindIndex(line); loc != nil {
				if (commentLoc != nil && commentLoc[0] < loc[0]) ||
					(multiCommentOpenLoc != nil && multiCommentOpenLoc[0] < loc[0]) ||
					(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] > loc[0]) {
					// then it's commented out
					continue
				}

				if match := rePkgName.FindStringSubmatch(string(line)); match != nil {
					// The first pass added the package, and nil skips the lines of one it did not.
					prePkg, _ = partialparsing.Program.PackageGet(partialparsing.Program.CXProgramNameIntern(ast.CXNameText(match[len(match)-1])))
				}
			}

			// finally, if we read a "var" and we're in global scope, we add the global without any type
			// the type will be determined later on
			if loc := reGlbl.FindIndex(line); loc != nil {
				if (commentLoc != nil && commentLoc[0] < loc[0]) ||
					(multiCommentOpenLoc != nil && multiCommentOpenLoc[0] < loc[0]) ||
					(multiCommentCloseLoc != nil && multiCommentCloseLoc[0] > loc[0]) || inBlock != 0 || inBlockLineStart+bytes.Count(line[:loc[0]], []byte("{"))-bytes.Count(line[:loc[0]], []byte("}")) != 0 {
					// then it's commented out or inside a block
					continue
				}
				if match := reGlblName.FindStringSubmatch(string(line)); match != nil && prePkg != nil {
					if _, err := prePkg.GlobalGet(astbuild.AST, astbuild.AST.CXProgramNameIntern(ast.CXNameText(match[len(match)-1]))); err != nil {
						// then it hasn't been added
						_, arg := ast.ArgumentMake(astbuild.AST, astbuild.AST.CXProgramNameIntern(ast.CXNameText(match[len(match)-1])), ast.SourceFileGidNil, 0)
						arg.Offset = valuetypes.InvalidPointer
						arg.Package = ast.CXPackageIndex(prePkg.Index)
						argIdx := ast.CXArgumentIndex(arg.Index)

						prePkg.GlobalAdd(astbuild.AST, argIdx)
					}
				}
			}
		}
		profiling.ProfileStop(profiling.ProfileStageName(srcNames[i]))
	}
	profiling.ProfileStop("2. globals")

	profiling.ProfileStart("3. cxpartialparsing")

	for i, source := range srcStrs {
		astbuild.AST.CxIrState.CxIrStateMngGrowBoundary()
		profiling.ProfileStart(profiling.ProfileStageName(srcNames[i]))
		source = source + "\n"
		// Each file selects its package with its package clause.
		astbuild.AST.CurrentPackage = -1
		partialparsing.CurrentFile = ast.SourceFileGidNil
		if len(srcNames) > 0 {
			partialparsing.CurrentFile = astbuild.AST.CXProgramSourceFileIntern(srcNames[i])
		}
		/*
			passone
		*/
		parseErrors += Passone(source)
		profiling.ProfileStop(profiling.ProfileStageName(srcNames[i]))
	}

	profiling.ProfileStop("3. cxpartialparsing")
	return parseErrors, packages
}

func SysInitFunctionAdd(prgrm *ast.CXProgram) error {
	prgrm.CxIrState.CxIrStateMngGrowBoundary()
	mainPkg, err := prgrm.PackageGet(prgrm.CxIrState.CxIrStateNameMain)
	if err != nil {
		return err
	}

	_, initFn := ast.FunctionMake(prgrm, prgrm.CxIrState.CxIrStateNameSysInit, astbuild.CurrentFile, astbuild.LineNo)
	fnIdx := mainPkg.FunctionAdd(prgrm, initFn)
	globalsMethodResultsDeclare(prgrm, prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx))

	globalsInitializersOrder(prgrm)
	//Init Expressions
	astbuild.FunctionDeclaration(prgrm, fnIdx, nil, nil, prgrm.SysInitExpressions)

	if _, err := mainPkg.SelectFunction(prgrm, prgrm.CxIrState.CxIrStateNameMain); err != nil {
		return err
	}
	return nil
}

// preliminaryImportFailed records that the import of path at line and column
// of file cannot be loaded, and adds an empty package in its place, so
// the passes import it and its members report no error of their own.
func preliminaryImportFailed(prgrm *ast.CXProgram, path syspackages.PackageImportPathText, file ast.SourceFileGid, line int, column int, reason string) {
	prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeImportFailed, file, line, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, path), ast.CompileErrorOperandIntern(prgrm, reason)})
	ident := preliminaryImportIdent(prgrm, path)
	prgrm.CXProgramImportFailedAdd(ident)
	if _, err := prgrm.PackageGet(ident); err != nil {
		prgrm.PackageAdd(ast.PackageMake(ident))
	}
}

// preliminaryImportIdent is the name of the package of the import path.
func preliminaryImportIdent(prgrm *ast.CXProgram, path syspackages.PackageImportPathText) stringpool.StringGid {
	return prgrm.CXProgramNameIntern(ast.CXNameText(path[strings.LastIndexByte(string(path), '/')+1:]))
}

// preliminaryImportSourceFilesOpen opens the .cx files of the import
// directory. The directory and every file are validated host paths.
func preliminaryImportSourceFilesOpen(importDirectoryText string) ([]hostpath.SourceFile, []*os.File, error) {
	importDirectory, err := hostpath.PathNew(importDirectoryText)
	if err != nil {
		return nil, nil, err
	}
	_, sourceFiles, sourceCode, err := sourceargs.ProjectDirectoryParse([]string{importDirectory.Text()}, false, hostpath.SourceFileInDirectoryNew)
	return sourceFiles, sourceCode, err
}

// preliminaryImport compiles the files of the package of the import path,
// sourceCode opened from sourceFiles. Their errors print with the errors of
// the program, and a package with errors is a failed import, whose members
// report no error of their own.
func preliminaryImport(prgrm *ast.CXProgram, path syspackages.PackageImportPathText, sourceFiles []hostpath.SourceFile, sourceCode []*os.File) {
	sources := make([]string, len(sourceCode))
	fileNames := make([]ast.CXSourceFilePathText, len(sourceCode))
	for index, file := range sourceCode {
		text, err := io.ReadAll(file)
		file.Close()
		if err != nil {
			prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeImportFailed, astbuild.CurrentFile, astbuild.LineNo, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, path), ast.CompileErrorOperandIntern(prgrm, err.Error())})
			prgrm.CXProgramImportFailedAdd(preliminaryImportIdent(prgrm, path))
			return
		}
		sources[index] = string(text)
	}
	for index, sourceFile := range sourceFiles {
		fileNames[index] = preliminaryImportPath(prgrm, sourceFile.Text())
	}
	records := prgrm.CXProgramCompileErrorCount()
	// The error return also counts the errors recorded before the import.
	parseSourceStrings(sources, fileNames)
	if prgrm.CXProgramCompileErrorCount() == records {
		return
	}
	ident := preliminaryImportIdent(prgrm, path)
	prgrm.CXProgramImportFailedAdd(ident)
	if pkg, err := prgrm.PackageGet(ident); err == nil {
		clear(pkg.Functions)
		clear(pkg.Structs)
		clear(pkg.Methods)
		pkg.Globals.Fields = nil
	}
}

// preliminarySourcePathDefault is the import directory of a program whose
// host set no ProgramSourcePath, the $CXPATH/src/ of an unset CXPATH.
const preliminarySourcePathDefault = "/src/"

// preliminarySourcePath is the directory the imports of prgrm resolve under,
// as text for filepath.
func preliminarySourcePath(prgrm *ast.CXProgram) string {
	if prgrm.ProgramSourcePath == (hostpath.Path{}) {
		return preliminarySourcePathDefault
	}
	return prgrm.ProgramSourcePath.Text()
}

// preliminaryImportPath is path relative to the working directory, or to
// the parent of the source path of prgrm as $CXPATH/..., so the errors do not depend on where
// the program is.
func preliminaryImportPath(prgrm *ast.CXProgram, path string) ast.CXSourceFilePathText {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if wd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(wd, path); err == nil && filepath.IsLocal(rel) {
			return ast.CXSourceFilePathText(filepath.ToSlash(rel))
		}
	}
	if root, err := filepath.Abs(filepath.Dir(preliminarySourcePath(prgrm))); err == nil {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			return ast.CXSourceFilePathText("$CXPATH/" + filepath.ToSlash(rel))
		}
	}
	return ast.CXSourceFilePathText(filepath.ToSlash(path))
}

// preliminaryImportReason is the text of err, which loading dir returned,
// with dir as preliminaryImportPath prints it.
func preliminaryImportReason(prgrm *ast.CXProgram, dir string, err error) string {
	shown := string(preliminaryImportPath(prgrm, dir))
	if errors.Is(err, fs.ErrNotExist) {
		return shown + ": source file or library not found"
	}
	return strings.ReplaceAll(err.Error(), dir, shown)
}

// preliminarySourceStringsBlank is source with the text inside its string
// literals replaced by spaces, so the line patterns of Preliminarystage find
// no package, type, var, import or brace in a string. Lines keep their
// lengths and comments are kept.
func preliminarySourceStringsBlank(source string) string {
	text := []byte(source)
	for index := 0; index < len(text); index++ {
		switch {
		case text[index] == '/' && index+1 < len(text) && text[index+1] == '/':
			for index < len(text) && text[index] != '\n' {
				index++
			}
		case text[index] == '/' && index+1 < len(text) && text[index+1] == '*':
			end := strings.Index(source[index+2:], "*/")
			if end < 0 {
				return string(text)
			}
			index += end + 3
		case text[index] == '"':
			for index++; index < len(text) && text[index] != '"' && text[index] != '\n'; index++ {
				if text[index] == '\\' && index+1 < len(text) && text[index+1] != '\n' {
					text[index] = ' '
					index++
				}
				text[index] = ' '
			}
		case text[index] == '`':
			for index++; index < len(text) && text[index] != '`'; index++ {
				if text[index] != '\n' {
					text[index] = ' '
				}
			}
		}
	}
	return string(text)
}
