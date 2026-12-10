package astbuild

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// ScopeGlobalName is one name of a global statement, `counter` or
// `config.Limit`, at its position. Package is StringGidNil for the own
// package.
type ScopeGlobalName struct {
	Package    stringpool.StringGid
	GlobalName stringpool.StringGid
	Line       int
	Column     int
}

// scopeGlobalDeclaration is a global a function declared, the name as
// written with its position, and whether the body used it.
type scopeGlobalDeclaration struct {
	key        SymbolTableKey
	globalName ScopeGlobalName
	used       bool
}

// scopeGlobalNameText returns the name as written, for an error.
func scopeGlobalNameText(prgrm *ast.CXProgram, globalName ScopeGlobalName) ast.CXNameText {
	if globalName.Package == stringpool.StringGidNil {
		return prgrm.CXProgramNameText(globalName.GlobalName)
	}
	return prgrm.CXProgramNameText(globalName.Package) + "." + prgrm.CXProgramNameText(globalName.GlobalName)
}

// scopeGlobalsState holds the global statements of the function being
// parsed, from its header to the end of FunctionDeclaration, see #486.
type scopeGlobalsState struct {
	function      ast.CXFunctionGid
	active        bool
	checking      bool
	statementSeen bool
	// maskingWarning is set by //cx:masking warning on the line before the
	// function, see #487.
	maskingWarning bool
	declarations   []scopeGlobalDeclaration
	reported       map[SymbolTableKey]bool
}

var scopeGlobals scopeGlobalsState

// ScopeGlobalsInitializer is set while the compiler parses the value of a
// global as the body of a function of its own, which declares no globals.
var ScopeGlobalsInitializer bool

// ScopeGlobalsBegin starts the global statements of the function fnIdx,
// whose header the parser just read.
func ScopeGlobalsBegin(fnIdx ast.CXFunctionGid) {
	fn := AST.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)
	scopeGlobals = scopeGlobalsState{function: fnIdx, active: !ScopeGlobalsInitializer, maskingWarning: importScopedDirectiveMasking(fn.FileName, fn.FileLine)}
	importScopedBegin()
}

// ScopeGlobalsStatementSeen records that the function body has a statement,
// after which a global statement is out of place.
func ScopeGlobalsStatementSeen() {
	scopeGlobals.statementSeen = true
}

// ScopeGlobalsDeclare records `global names` at line and column, braceDepth
// braces deep, which must be among the first statements of the body.
func ScopeGlobalsDeclare(prgrm *ast.CXProgram, names []ScopeGlobalName, braceDepth int, line int, column int) {
	if !scopeGlobals.active || scopeGlobals.statementSeen || braceDepth != 1 {
		prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeGlobalDeclarationPlacement, CurrentFile, line, column, ast.CompileErrorOperands{})
		return
	}
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	for _, globalName := range names {
		target := pkg
		if globalName.Package != stringpool.StringGidNil {
			imported, err := pkg.ImportGet(prgrm, globalName.Package)
			if err != nil {
				prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeGlobalDeclarationPackageMissing, CurrentFile, globalName.Line, globalName.Column, ast.CompileErrorOperands{int64(globalName.Package), ast.CompileErrorOperandIntern(prgrm, scopeGlobalNameText(prgrm, globalName))})
				continue
			}
			target = imported
		}
		// A global an import into scope brings in is declared by its name alone.
		if globalName.Package == stringpool.StringGidNil {
			if source := importScopedGlobalPackage(prgrm, pkg, globalName.GlobalName); source != nil {
				target = source
			}
		}
		if _, err := target.GlobalGet(prgrm, globalName.GlobalName); err != nil {
			if !prgrm.CXProgramImportFailed(target.NameGid) {
				prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeGlobalDeclarationMissing, CurrentFile, globalName.Line, globalName.Column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, scopeGlobalNameText(prgrm, globalName)), int64(target.NameGid)})
			}
			continue
		}
		key := SymbolTableKey{SymbolTableKeyPackage: target.NameGid, SymbolTableKeyName: globalName.GlobalName}
		if scopeGlobalsDeclared(key) != nil {
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeGlobalDeclarationRepeated, CurrentFile, globalName.Line, globalName.Column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, scopeGlobalNameText(prgrm, globalName))})
			continue
		}
		scopeGlobals.declarations = append(scopeGlobals.declarations, scopeGlobalDeclaration{key: key, globalName: globalName})
	}
}

// scopeGlobalsDeclared returns the declaration of the global key in the
// function being parsed, nil when it has none.
func scopeGlobalsDeclared(key SymbolTableKey) *scopeGlobalDeclaration {
	for index := range scopeGlobals.declarations {
		if scopeGlobals.declarations[index].key == key {
			return &scopeGlobals.declarations[index]
		}
	}
	return nil
}

// scopeGlobalsCheckBegin starts checking the uses of globals in fnIdx, when
// the parser read its header.
func scopeGlobalsCheckBegin(fnIdx ast.CXFunctionGid) {
	scopeGlobals.checking = scopeGlobals.active && scopeGlobals.function == fnIdx
}

// scopeGlobalsUse records that the function uses the global ident of symPkg
// at details. A global the function did not declare is a compile error once.
// A const needs no declaration (skycoin-cx#683).
func scopeGlobalsUse(prgrm *ast.CXProgram, symPkg *ast.CXPackage, ident stringpool.StringGid, details ast.CXArgumentDebugGid) {
	if !scopeGlobals.checking {
		return
	}
	key := SymbolTableKey{SymbolTableKeyPackage: symPkg.NameGid, SymbolTableKeyName: ident}
	if declaration := scopeGlobalsDeclared(key); declaration != nil {
		declaration.used = true
		return
	}
	if prgrm.CXProgramGlobalConstant(ast.CXPackageIndex(symPkg.Index), ident) {
		return
	}
	if scopeGlobals.reported[key] {
		return
	}
	if scopeGlobals.reported == nil {
		scopeGlobals.reported = make(map[SymbolTableKey]bool)
	}
	scopeGlobals.reported[key] = true
	text := prgrm.CXProgramNameText(ident)
	if pkg, err := prgrm.CurrentPackageGet(); err == nil && pkg.NameGid != symPkg.NameGid {
		text = prgrm.CXProgramNameText(symPkg.NameGid) + "." + text
	}
	fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(scopeGlobals.function)
	textGid := ast.CompileErrorOperandIntern(prgrm, text)
	prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeGlobalUndeclared, details, ast.CompileErrorOperands{int64(fn.NameGid), textGid, textGid})
}

// scopeGlobalsEnd reports the declared globals the function did not use and
// ends its global statements.
func scopeGlobalsEnd(prgrm *ast.CXProgram) {
	if scopeGlobals.checking {
		fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(scopeGlobals.function)
		for _, declaration := range scopeGlobals.declarations {
			if !declaration.used {
				prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeGlobalDeclaredUnused, fn.FileName, declaration.globalName.Line, declaration.globalName.Column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, scopeGlobalNameText(prgrm, declaration.globalName)), int64(fn.NameGid)})
			}
		}
		scopeGlobals = scopeGlobalsState{}
	}
	importScopedBegin()
}

// scopeShadowCheck reports a local, parameter or result named like a global,
// import, function or type of pkg, or a variable of an outer scope (#486).
func scopeShadowCheck(prgrm *ast.CXProgram, symbolTable *SymbolTable, pkg *ast.CXPackage, typeSig *ast.CXTypeSignature) {
	if !scopeGlobals.checking {
		return
	}
	variableName := StripNameNumber(prgrm, typeSig.NameGid)
	operands := func(file ast.SourceFileGid, line int, column int) ast.CompileErrorOperands {
		return ast.CompileErrorOperands{int64(variableName), int64(file), int64(line), int64(column)}
	}
	if glbl, err := pkg.GlobalGet(prgrm, variableName); err == nil {
		file, line, column := ast.CXArgumentDebugPosition(prgrm, glbl.ArgDetails)
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeShadowGlobal, typeSig.ArgDetails, operands(file, line, column))
		return
	}
	if _, found := pkg.Imports[variableName]; found {
		position := prgrm.ImportPositions[ast.CXProgramImportKey{ImportPackage: pkg.NameGid, ImportName: variableName}]
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeShadowImport, typeSig.ArgDetails, operands(position.ImportFile, position.ImportLine, position.ImportColumn))
		return
	}
	if fnIdx, found := pkg.Functions[variableName]; found {
		fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeShadowFunction, typeSig.ArgDetails, operands(fn.FileName, fn.FileLine, fn.FileColumn))
		return
	}
	if strctIdx, found := pkg.Structs[variableName]; found {
		strct := prgrm.StructFromArrayGet(strctIdx)
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeShadowType, typeSig.ArgDetails, operands(strct.FileName, strct.FileLine, strct.FileColumn))
		return
	}
	key := SymbolTableKey{SymbolTableKeyPackage: pkg.NameGid, SymbolTableKeyName: variableName}
	for scope := len(symbolTable.symbolsIndex) - 2; scope >= 0; scope-- {
		if symIdx, found := symbolTable.symbolsIndex[scope][key]; found {
			outer := prgrm.CXTypeSignatureFromArrayGet(symbolTable.symbols[symIdx])
			file, line, column := ast.CXArgumentDebugPosition(prgrm, outer.ArgDetails)
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeShadowVariable, typeSig.ArgDetails, operands(file, line, column))
			return
		}
	}
	importScopedMaskCheck(prgrm, pkg, typeSig, variableName)
}
