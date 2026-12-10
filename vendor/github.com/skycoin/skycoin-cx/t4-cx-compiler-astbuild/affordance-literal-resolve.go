package astbuild

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// AffordanceClauseParsed is one clause of an aff literal as the parser
// reads it, name(argument).
type AffordanceClauseParsed struct {
	AffordanceClauseParsedName     ast.AffordanceClauseName
	AffordanceClauseParsedArgument ast.CXNameText
	AffordanceClauseParsedLine     int
	AffordanceClauseParsedColumn   int
}

// AffordanceLiteral compiles the aff literal #{clauses}. It writes a zero
// aff value to the data segment, which AffordanceLiteralsResolve fills once
// every function body is compiled.
func AffordanceLiteral(prgrm *ast.CXProgram, clauses []AffordanceClauseParsed, line int) []ast.CXExpression {
	literal := ast.AffordanceLiteral{
		AffordanceLiteralPackage:   prgrm.CurrentPackage,
		AffordanceLiteralFile:      CurrentFile,
		AffordanceLiteralFirstLine: line,
	}
	for _, clause := range clauses {
		kind := ast.AffordanceClauseCount
		for candidate, clauseName := range ast.AffordanceClauseNames {
			if clauseName == clause.AffordanceClauseParsedName {
				kind = ast.AffordanceClause(candidate)
			}
		}
		if kind == ast.AffordanceClauseCount {
			affordanceErrorAt(prgrm, clause.AffordanceClauseParsedLine, clause.AffordanceClauseParsedColumn, "unknown clause '"+ast.CompileErrorDescriptionText(clause.AffordanceClauseParsedName)+"', expected mem, pkg, fn, var or strct")
			continue
		}
		argument := &literal.AffordanceLiteralClauses[kind]
		if argument.AffordanceClauseArgumentName != stringpool.StringGidNil {
			affordanceErrorAt(prgrm, clause.AffordanceClauseParsedLine, clause.AffordanceClauseParsedColumn, "clause '"+ast.CompileErrorDescriptionText(clause.AffordanceClauseParsedName)+"' given twice")
			continue
		}
		argument.AffordanceClauseArgumentName = prgrm.CXProgramNameIntern(clause.AffordanceClauseParsedArgument)
		argument.AffordanceClauseArgumentLine = clause.AffordanceClauseParsedLine
		argument.AffordanceClauseArgumentColumn = clause.AffordanceClauseParsedColumn
	}
	literal.AffordanceLiteralOffset = prgrm.Data.StartsAt + prgrm.Data.SizeBytes
	prgrm.CXProgramAffordanceLiteralAdd(literal)
	return PrimaryExpressionsWrite(prgrm, valuetypes.AFF, make([]byte, valuetypes.AffSizeBytes), false)
}

// AffordanceLiteralsResolve writes the value of each aff literal compiled
// since the last call, or records why it has none.
func AffordanceLiteralsResolve(prgrm *ast.CXProgram) {
	for _, literal := range prgrm.CXProgramAffordanceLiteralsTake() {
		if affordance, ok := affordanceLiteralValue(prgrm, &literal); ok {
			ast.AffordanceValueWrite(prgrm.Memory, literal.AffordanceLiteralOffset, affordance)
		}
	}
}

// affordanceLiteralValue resolves the names of literal. mem stands alone, a
// package defaults to the one of the literal, and var names a global, or a
// variable of the function of fn.
func affordanceLiteralValue(prgrm *ast.CXProgram, literal *ast.AffordanceLiteral) (ast.AffordanceValue, bool) {
	affordance := ast.AffordanceValue{AffordanceValuePackage: -1, AffordanceValueTarget: -1, AffordanceValueVariable: -1}
	clauses := &literal.AffordanceLiteralClauses
	present := func(clause ast.AffordanceClause) bool {
		return clauses[clause].AffordanceClauseArgumentName != stringpool.StringGidNil
	}
	argumentName := func(clause ast.AffordanceClause) ast.CompileErrorDescriptionText {
		return ast.CompileErrorDescriptionText(prgrm.CXProgramNameText(clauses[clause].AffordanceClauseArgumentName))
	}
	fail := func(clause ast.AffordanceClause, text ast.CompileErrorDescriptionText) (ast.AffordanceValue, bool) {
		affordanceErrorFile(prgrm, literal.AffordanceLiteralFile, clauses[clause].AffordanceClauseArgumentLine, clauses[clause].AffordanceClauseArgumentColumn, text)
		return affordance, false
	}

	if present(ast.AffordanceClauseMemory) {
		for clause := ast.AffordanceClausePackage; clause < ast.AffordanceClauseCount; clause++ {
			if present(clause) {
				return fail(clause, "mem cannot be combined with "+ast.CompileErrorDescriptionText(ast.AffordanceClauseNames[clause]))
			}
		}
		for segment, segmentName := range ast.AffordanceMemoryNames {
			if segmentName == ast.AffordanceMemoryName(prgrm.CXProgramNameText(clauses[ast.AffordanceClauseMemory].AffordanceClauseArgumentName)) {
				affordance.AffordanceValueKind = ast.AffordanceKindMemory
				affordance.AffordanceValueTarget = int32(segment)
				return affordance, true
			}
		}
		return fail(ast.AffordanceClauseMemory, "unknown memory '"+argumentName(ast.AffordanceClauseMemory)+"', expected data, stack or heap")
	}
	if !present(ast.AffordanceClausePackage) && !present(ast.AffordanceClauseFunction) && !present(ast.AffordanceClauseVariable) && !present(ast.AffordanceClauseStruct) {
		affordance.AffordanceValueKind = ast.AffordanceKindProgram
		return affordance, true
	}
	if present(ast.AffordanceClauseStruct) && present(ast.AffordanceClauseFunction) {
		return fail(ast.AffordanceClauseStruct, "strct cannot be combined with fn")
	}
	if present(ast.AffordanceClauseStruct) && present(ast.AffordanceClauseVariable) {
		return fail(ast.AffordanceClauseStruct, "strct cannot be combined with var")
	}

	pkg, err := prgrm.PackageFromArrayGet(literal.AffordanceLiteralPackage)
	if err != nil {
		return affordance, false
	}
	if present(ast.AffordanceClausePackage) && clauses[ast.AffordanceClausePackage].AffordanceClauseArgumentName != pkg.NameGid {
		imported, ok := pkg.Imports[clauses[ast.AffordanceClausePackage].AffordanceClauseArgumentName]
		if !ok {
			return fail(ast.AffordanceClausePackage, "package '"+argumentName(ast.AffordanceClausePackage)+"' is not imported")
		}
		if pkg, err = prgrm.PackageFromArrayGet(imported); err != nil {
			return affordance, false
		}
	}
	affordance.AffordanceValuePackage = ast.CXPackageIndex(pkg.Index)
	affordance.AffordanceValueKind = ast.AffordanceKindPackage

	if present(ast.AffordanceClauseStruct) {
		index, ok := pkg.Structs[clauses[ast.AffordanceClauseStruct].AffordanceClauseArgumentName]
		if !ok {
			return fail(ast.AffordanceClauseStruct, "struct '"+argumentName(ast.AffordanceClauseStruct)+"' is not in package '"+ast.CompileErrorDescriptionText(prgrm.CXProgramNameText(pkg.NameGid))+"'")
		}
		affordance.AffordanceValueKind = ast.AffordanceKindStruct
		affordance.AffordanceValueTarget = int32(index)
		return affordance, true
	}

	var fn *ast.CXFunction
	if present(ast.AffordanceClauseFunction) {
		index, ok := pkg.Functions[clauses[ast.AffordanceClauseFunction].AffordanceClauseArgumentName]
		if !ok {
			return fail(ast.AffordanceClauseFunction, "function '"+argumentName(ast.AffordanceClauseFunction)+"' is not in package '"+ast.CompileErrorDescriptionText(prgrm.CXProgramNameText(pkg.NameGid))+"'")
		}
		fn = prgrm.CxIrState.CXFunctionMng.CXFunctionGet(index)
		affordance.AffordanceValueKind = ast.AffordanceKindFunction
		affordance.AffordanceValueTarget = int32(ast.CXFunctionGidSlot(index))
	}

	if present(ast.AffordanceClauseVariable) {
		variableName := clauses[ast.AffordanceClauseVariable].AffordanceClauseArgumentName
		if fn == nil {
			if pkg.Globals != nil {
				for _, field := range pkg.Globals.Fields {
					if prgrm.CXTypeSignatureFromArrayGet(field).NameGid == variableName {
						affordance.AffordanceValueKind = ast.AffordanceKindGlobal
						affordance.AffordanceValueVariable = field
						return affordance, true
					}
				}
			}
			return fail(ast.AffordanceClauseVariable, "global '"+argumentName(ast.AffordanceClauseVariable)+"' is not in package '"+ast.CompileErrorDescriptionText(prgrm.CXProgramNameText(pkg.NameGid))+"'")
		}
		variable, found, ambiguous := affordanceFunctionVariable(prgrm, fn, variableName)
		if !found {
			return fail(ast.AffordanceClauseVariable, "variable '"+argumentName(ast.AffordanceClauseVariable)+"' is not in function '"+argumentName(ast.AffordanceClauseFunction)+"'")
		}
		if ambiguous {
			return fail(ast.AffordanceClauseVariable, "variable '"+argumentName(ast.AffordanceClauseVariable)+"' is declared in more than one block of function '"+argumentName(ast.AffordanceClauseFunction)+"'")
		}
		affordance.AffordanceValueKind = ast.AffordanceKindLocal
		affordance.AffordanceValueVariable = variable
	}
	return affordance, true
}

// affordanceFunctionVariable finds the parameter, result or local variable
// name of fn, as the first statement that writes it as a whole. ambiguous
// is set when sibling blocks of fn each declare a variable name at its own
// offset.
func affordanceFunctionVariable(prgrm *ast.CXProgram, fn *ast.CXFunction, variableName stringpool.StringGid) (variable ast.CXTypeSignatureIndex, found bool, ambiguous bool) {
	for _, parameters := range [2][]ast.CXTypeSignatureIndex{fn.InputsGet(prgrm), fn.OutputsGet(prgrm)} {
		for _, index := range parameters {
			if StripNameNumber(prgrm, prgrm.CXTypeSignatureFromArrayGet(index).NameGid) == variableName {
				return index, true, false
			}
		}
	}
	variable = -1
	var offset valuetypes.Pointer
	for e := range fn.Expressions {
		if fn.Expressions[e].Type != ast.CXOperationTypeAtomicOperator {
			continue
		}
		cxAtomicOp, err := prgrm.CXAtomicOpGet(fn.Expressions[e].Index)
		if err != nil {
			continue
		}
		for _, index := range cxAtomicOp.OutputsGet(prgrm) {
			signature := prgrm.CXTypeSignatureFromArrayGet(index)
			if StripNameNumber(prgrm, signature.NameGid) != variableName || !ast.CXTypeSignatureWhole(prgrm, signature) {
				continue
			}
			if !found {
				variable, found, offset = index, true, signature.OffsetGet(prgrm)
			} else if signature.OffsetGet(prgrm) != offset {
				return variable, found, true
			}
		}
	}
	return variable, found, false
}

func affordanceErrorAt(prgrm *ast.CXProgram, line int, column int, text ast.CompileErrorDescriptionText) {
	affordanceErrorFile(prgrm, CurrentFile, line, column, text)
}

func affordanceErrorFile(prgrm *ast.CXProgram, file ast.SourceFileGid, line int, column int, text ast.CompileErrorDescriptionText) {
	prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeAffordanceInvalid, file, line, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, text)})
}
