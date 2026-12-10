package fullparsing

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
)

// ParserActionAssignmentExpression is the action of an assignment, shared by
// assignment_expression and the for clauses.
func ParserActionAssignmentExpression(left []ast.CXExpression, operator astbuild.CXOperatorSymbolText, right []ast.CXExpression) []ast.CXExpression {
	if operator == ":=" {
		left = astbuild.ImportScopedShortDeclaration(astbuild.AST, left)
	}
	assignmentExpressions := left

	if right == nil {
		assignmentExpressions = nil
	}
	if right != nil {
		for i := 0; i < len(right); i++ {
			if right[i].Type != ast.CXOperationTypeLine {
				if right[i].TypeArrayLiteral() {
					if operator != "=" && operator != ":=" {
						astbuild.CompileErrorStatementAdd(astbuild.AST, "only = and := assign an array or struct literal")
						return nil
					}
					if operator == ":=" {
						for _, from := range right {
							if from.Type == ast.CXOperationTypeLine {
								continue
							}

							// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
							// Now an arena getter, site S1493.
							fromExpression, err := astbuild.AST.CXAtomicOpGet(from.Index)
							if err != nil {
								astbuild.CompileErrorStatementFailureAdd(astbuild.AST, err)
								return nil
							}

							// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
							// Now an arena getter, site S1494.
							fromExpressionOutputTypeSig := astbuild.AST.CXTypeSignatureFromArrayGet(fromExpression.OutputsGet(astbuild.AST)[0])
							fromExpressionOutputIdx := fromExpressionOutputTypeSig.Meta
							// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
							// Now an arena getter, site S1773.
							astbuild.AST.CXArgGet(ast.CXArgumentIndex(fromExpressionOutputIdx)).PreviouslyDeclared = true
						}
					}
					assignmentExpressions = astbuild.ArrayLiteralAssignment(astbuild.AST, left, right)
				} else if right[len(right)-1].TypeStructLiteral() {
					if operator != "=" && operator != ":=" {
						astbuild.CompileErrorStatementAdd(astbuild.AST, "only = and := assign an array or struct literal")
						return nil
					}
					if operator == ":=" {
						for _, from := range right {
							if from.Type == ast.CXOperationTypeLine {
								continue
							}

							// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
							// Now an arena getter, site S1495.
							fromExpression, err := astbuild.AST.CXAtomicOpGet(from.Index)
							if err != nil {
								astbuild.CompileErrorStatementFailureAdd(astbuild.AST, err)
								return nil
							}

							// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
							// Now an arena getter, site S1496.
							fromExpressionOutputTypeSig := astbuild.AST.CXTypeSignatureFromArrayGet(fromExpression.OutputsGet(astbuild.AST)[0])
							fromExpressionOutputIdx := fromExpressionOutputTypeSig.Meta
							// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
							// Now an arena getter, site S1774.
							astbuild.AST.CXArgGet(ast.CXArgumentIndex(fromExpressionOutputIdx)).PreviouslyDeclared = true
						}
					}
					assignmentExpressions = astbuild.StructLiteralAssignment(astbuild.AST, left, right)
				} else {
					assignmentExpressions = astbuild.AssignmentStatement(astbuild.AST, left, operator, right)
				}

				break
			}
		}
	}
	return assignmentExpressions
}

// ParserActionExpressionStatement is the action of an expression statement,
// shared by expression_statement and the for clauses.
func ParserActionExpressionStatement(exprs []ast.CXExpression) []ast.CXExpression {
	exprs = astbuild.MethodCallStatement(astbuild.AST, exprs)
	var statementExpressions []ast.CXExpression
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorAlloc(), phase 4 #341.
	// Now a heap literal, site S1497.
	var lastFirstAtomicOp *ast.CXAtomicOperator = &ast.CXAtomicOperator{}
	var err error

	if len(exprs) > 0 {
		lastFirstAtomicOp, err = astbuild.AST.CXAtomicOpFromExpressionsGet(exprs, len(exprs)-1)
		if err != nil {
			astbuild.CompileErrorStatementFailureAdd(astbuild.AST, err)
			return nil
		}
	}
	lastFirstAtomicOpOperator := astbuild.AST.CxIrState.CxIrStateFunctionGetOrNil(lastFirstAtomicOp.Callee)

	if len(exprs) > 0 && lastFirstAtomicOpOperator == nil && !exprs[len(exprs)-1].TypeMethodCall() && !astbuild.ExpressionsDeclareInvalid(astbuild.AST, exprs) {
		outs := lastFirstAtomicOp.OutputsGet(astbuild.AST)

		if len(outs) > 0 {
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S1499.
			outTypeSig := astbuild.AST.CXTypeSignatureFromArrayGet(outs[0])
			astbuild.AST.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidExpression, outTypeSig.ArgDetails, ast.CompileErrorOperands{})
		} else {
			astbuild.AST.CXProgramCompileErrorAdd(ast.CompileErrorCodeInvalidExpression, astbuild.CurrentFile, astbuild.LineNo, ast.CompileErrorOperands{})
		}
		statementExpressions = nil
	} else if len(exprs) > 0 && exprs[0].Type != ast.CXOperationTypeLine {
		// test() and assert report the CXOperationTypeLine before them (skycoin-cx#254)
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Also state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346. Site S1500 S1501.
		statementExpressions = append([]ast.CXExpression{*astbuild.CXLineExpressionCurrentMake(astbuild.AST)}, exprs...)
	} else {
		statementExpressions = exprs
	}
	return statementExpressions
}

// ParserActionLoopCondition keeps a literal or variable loop condition as
// it is, which IterationExpressions reads in place (skycoin-cx#21).
func ParserActionLoopCondition(exprs []ast.CXExpression) []ast.CXExpression {
	if len(exprs) > 0 && exprs[len(exprs)-1].Type != ast.CXOperationTypeLine && !exprs[len(exprs)-1].TypeMethodCall() {
		cxAtomicOp, err := astbuild.AST.CXAtomicOpFromExpressionsGet(exprs, len(exprs)-1)
		if err != nil {
			astbuild.CompileErrorStatementFailureAdd(astbuild.AST, err)
			return nil
		}
		if astbuild.AST.CxIrState.CxIrStateFunctionGetOrNil(cxAtomicOp.Callee) == nil {
			return exprs
		}
	}
	return ParserActionExpressionStatement(exprs)
}

// ParserActionLabeledStatement labels every expression of a statement that
// has no label yet, so a nested goto keeps its target and a nested label stays.
func ParserActionLabeledStatement(label ast.CXNameText, exprs []ast.CXExpression) []ast.CXExpression {
	labelGid := astbuild.AST.CXProgramNameIntern(label)
	first := -1
	labeled := false
	for i, expr := range exprs {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		if first < 0 {
			first = i
		}
		if astbuild.AST.CXAtomicOps[expr.Index].Label == stringpool.StringGidNil {
			astbuild.AST.CXAtomicOps[expr.Index].Label = labelGid
			labeled = true
		}
	}
	if !labeled && first >= 0 {
		astbuild.AST.CXAtomicOps[exprs[first].Index].Label = labelGid
	}
	return exprs
}

// ParserActionMultipleAssignment is the action of a, b = x, y and a, b := x, y.
// Every value is held in a variable before any target is assigned, as in Go.
func ParserActionMultipleAssignment(targets [][]ast.CXExpression, operator astbuild.CXOperatorSymbolText, values [][]ast.CXExpression) []ast.CXExpression {
	if operator == ":=" {
		for index := range targets {
			targets[index] = astbuild.ImportScopedShortDeclaration(astbuild.AST, targets[index])
		}
	}
	for _, exprs := range append(append([][]ast.CXExpression(nil), targets...), values...) {
		if len(exprs) == 0 {
			return nil
		}
	}
	if len(values) == 1 {
		assignmentExpressions := astbuild.MultipleAssignmentCall(astbuild.AST, targets, operator, values[0])
		if operator == ":=" {
			astbuild.ShortDeclarationShare(astbuild.AST, targets, assignmentExpressions)
		}
		return assignmentExpressions
	}
	if len(values) != len(targets) {
		astbuild.AST.CXProgramCompileErrorAdd(ast.CompileErrorCodeAssignmentCount, astbuild.CurrentFile, astbuild.LineNo, ast.CompileErrorOperands{int64(len(targets)), int64(len(values))})
		if operator == ":=" {
			return astbuild.ShortDeclarationTargetsInvalid(astbuild.AST, targets)
		}
		return nil
	}

	var assignmentExpressions []ast.CXExpression
	names := make([]stringpool.StringGid, len(values))
	for i, valueExpressions := range values {
		names[i] = astbuild.MultipleValueName(astbuild.AST)
		astbuild.SingleValueCheck(astbuild.AST, valueExpressions)
		assignmentExpressions = append(assignmentExpressions, ParserActionAssignmentExpression(astbuild.MultipleValueRead(astbuild.AST, names[i]), ":=", valueExpressions)...)
	}
	start := len(assignmentExpressions)
	for i, target := range targets {
		assignmentExpressions = append(assignmentExpressions, ParserActionAssignmentExpression(target, operator, astbuild.MultipleValueRead(astbuild.AST, names[i]))...)
	}
	if operator == ":=" {
		astbuild.ShortDeclarationShare(astbuild.AST, targets, assignmentExpressions[start:])
	}
	return assignmentExpressions
}

// ParserActionDeclareLocals declares the locals of var a, b T and var a, b T =
// x, y, which evaluates every value before it assigns any, as in Go. A spec
// without a type, var a, b = x, y, is a, b := x, y.
func ParserActionDeclareLocals(names []*ast.CXArgument, spec *ast.CXArgument, values [][]ast.CXExpression, initialized bool) []ast.CXExpression {
	astbuild.ImportScopedLocalsDeclare(astbuild.AST, names)
	if spec != nil && (!initialized || len(names) == 1 && len(values) == 1) {
		var declarationExpressions []ast.CXExpression
		for i, localArgument := range names {
			nameSpec := spec
			if i < len(names)-1 {
				nameSpec = astbuild.DeclarationSpecifiersCopy(astbuild.AST, spec)
			}
			var initializer []ast.CXExpression
			if initialized {
				initializer = values[0]
			}
			declarationExpressions = append(declarationExpressions, astbuild.LocalDeclare(astbuild.AST, localArgument, nameSpec, initializer, initialized)...)
		}
		return declarationExpressions
	}

	_, line, column := ast.CXArgumentDebugPosition(astbuild.AST, names[0].ArgDetails)
	position := astbuild.TokenPositionPush(line, column)
	defer astbuild.TokenPositionPop(position)
	var declarationExpressions []ast.CXExpression
	targets := make([][]ast.CXExpression, len(names))
	for i, localArgument := range names {
		targets[i] = astbuild.PrimaryIdentifier(astbuild.AST, astbuild.AST.CXProgramNameText(localArgument.NameGid))
		if spec == nil {
			continue
		}
		nameSpec := spec
		if i < len(names)-1 {
			nameSpec = astbuild.DeclarationSpecifiersCopy(astbuild.AST, spec)
		}
		declarationExpressions = append(declarationExpressions, astbuild.LocalDeclare(astbuild.AST, localArgument, nameSpec, nil, false)...)
	}
	if spec != nil {
		if len(targets) == 1 && len(values) == 1 {
			return append(declarationExpressions, ParserActionAssignmentExpression(targets[0], "=", values[0])...)
		}
		return append(declarationExpressions, ParserActionMultipleAssignment(targets, "=", values)...)
	}
	if len(targets) == 1 && len(values) == 1 {
		astbuild.AST.CXArgBuilderRelease(names[0])
		return ParserActionAssignmentExpression(targets[0], ":=", values[0])
	}
	if declarationExpressions = ParserActionMultipleAssignment(targets, ":=", values); declarationExpressions != nil {
		for _, localArgument := range names {
			astbuild.AST.CXArgBuilderRelease(localArgument)
		}
		return declarationExpressions
	}
	// The names of var a, b = 1 are invalid, so their uses report nothing more
	// than the count, as the global form does.
	for _, localArgument := range names {
		declarationExpressions = append(declarationExpressions, astbuild.LocalDeclare(astbuild.AST, localArgument, astbuild.DeclarationSpecifiersBasic(astbuild.AST, valuetypes.INVALID), nil, false)...)
	}
	return declarationExpressions
}

// ParserActionStructLiteralComma reports T{,}, a struct literal with no
// fields that ends in a comma, which Go does not allow.
func ParserActionStructLiteralComma(fields []ast.CXExpression, comma bool) {
	if comma && len(fields) == 0 {
		astbuild.AST.CXProgramCompileErrorAddLine(ast.CompileErrorCodeSyntax, astbuild.CurrentFile, astbuild.LineNo, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(astbuild.AST, "unexpected comma, expected name")})
	}
}
