package astbuild

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// assignStructLiteralFields converts a struct literal to a series of struct field assignments.
// For example, `foo = Item{x: 10, y: 20}` is converted to: `foo.x = 10; foo.y = 20;`.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and array of the program.
//	toExprs - toExprs are the array of expressions that contains the data needed
//			  to construct the series of struct field assignments.
//	fromExprs - fromExprs are the array of expressions that will contain the
//			    series of struct field assignments.
//	structLiteralName - name of the struct, in the example above this is "foo".
func assignStructLiteralFields(prgrm *ast.CXProgram, toExprs []ast.CXExpression, fromExprs []ast.CXExpression, structLiteralName stringpool.StringGid) []ast.CXExpression {
	toExpression, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, 0)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	for _, fromExpr := range fromExprs {
		if fromExpr.Type == ast.CXOperationTypeLine || fromExpr.TypeMethodCall() {
			continue
		}
		// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
		// Now an arena getter, site S0512.
		expression, err := prgrm.CXAtomicOpGet(fromExpr.Index)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}

		expressionOutputTypeSigIdx := expression.OutputsGet(prgrm)[0]
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0513.
		expressionOutput := prgrm.CXTypeSignatureFromArrayGet(expressionOutputTypeSigIdx)

		if expressionOutput.Type == ast.TypeCXArgumentDeprecate {
			expressionOutputIdx := ast.CXArgumentIndex(expressionOutput.Meta)

			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1634.
			prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).NameGid = structLiteralName
			expressionOutput.NameGid = structLiteralName

			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0514.
			toExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(toExpression.OutputsGet(prgrm)[0])
			// nil for an atomic output.
			var toExpressionOutput *ast.CXArgument
			if toExpressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0516.
				toExpressionOutput = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(toExpressionOutputTypeSig.Meta))
			} else if toExpressionOutputTypeSig.Type == ast.TypeAtomic || toExpressionOutputTypeSig.Type == ast.TypePointerAtomic {
				// TODO: Improve when possible
				// Do nothing for now since len(toExpressionOutput.Indexes) > 0
				// of type atomics and type pointer atomics are always 0
			} else {
				CompileErrorStatementAdd(prgrm, "type is not known")
				return nil
			}

			if toExpressionOutput != nil && len(toExpressionOutput.Indexes) > 0 {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S1635.
				prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).Lengths = toExpressionOutput.Lengths
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S1636.
				prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).Indexes = toExpressionOutput.Indexes
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S1637.
				prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).DereferenceOperations = append(prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).DereferenceOperations, opcodetable.DerefArray)
			}

			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1638.
			prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).DereferenceOperations = append(prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).DereferenceOperations, opcodetable.DerefField)
		} else {
			CompileErrorStatementAdd(prgrm, "type is not type cx argument deprecate")
			return nil
		}
	}

	return fromExprs
}

// StructLiteralAssignment handles struct literals, e.g. `Item{x: 10, y: 20}`, and references to
// struct literals, e.g. `&Item{x: 10, y: 20}` in assignment expressions.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and array of the program.
//	toExprs - toExprs are the array of expressions that contains the data needed
//			  to construct the series of struct field assignments.
//	fromExprs - fromExprs are the array of expressions that will contain the
//				series of struct field assignments.
func StructLiteralAssignment(prgrm *ast.CXProgram, toExprs []ast.CXExpression, fromExprs []ast.CXExpression) []ast.CXExpression {
	if len(toExprs) == 0 || len(fromExprs) == 0 {
		CompileErrorStatementAdd(prgrm, "assignment without a target or a value")
		return nil
	}
	lastFromExpr := fromExprs[len(fromExprs)-1]

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0517.
	lastFromExpression, err := prgrm.CXAtomicOpGet(lastFromExpr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	toExpression, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, 0)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	lastFromCXLine, _ := prgrm.PreviousCXLineGet(fromExprs, len(fromExprs)-1)

	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0518.
	lastFromExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(lastFromExpression.OutputsGet(prgrm)[0])
	var lastFromExpressionOutputArg *ast.CXArgument
	if lastFromExpressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0520.
		lastFromExpressionOutputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(lastFromExpressionOutputTypeSig.Meta))
	} else {
		CompileErrorStatementAdd(prgrm, "type is not cx argument deprecate")
		return nil
	}

	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0521.
	toExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(toExpression.OutputsGet(prgrm)[0])

	// If the last expression in `fromExprs` is declared as pointer
	// then it means the whole struct literal needs to be passed by reference.
	if !declarationSpecifierFound(lastFromExpressionOutputArg.AssignmentElementGet(prgrm), opcodetable.DeclarationPointer) {
		return assignStructLiteralFields(prgrm, toExprs, fromExprs, toExpressionOutputTypeSig.NameGid)
	} else {
		// And we also need an auxiliary variable to point to,
		// otherwise we'd be trying to assign the fields to a nil value.
		outField := lastFromExpressionOutputArg
		auxName := temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
		_, aux := ast.ArgumentMake(prgrm, auxName, lastFromCXLine.FileName, lastFromCXLine.LineSourceIndex)
		aux.TypeSet(outField.Type)
		aux.DeclarationSpecifiers = append(aux.DeclarationSpecifiers, opcodetable.DeclarationPointer)
		aux.StructType = outField.StructType
		aux.SizeBytes = outField.SizeBytes
		aux.PreviouslyDeclared = true
		aux.Package = lastFromExpression.Package

		auxTypeSigIdx := ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, aux)

		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0524.
		declExprCXLine := ast.CXLineExpressionMake(prgrm, lastFromCXLine.FileName, lastFromCXLine.LineSourceIndex, lastFromCXLine.LineSourceTextGid)
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0525.
		declExpr := ast.AtomicOperatorExpressionMake(prgrm, nil)
		declExpressionIdx := declExpr.Index

		prgrm.CXAtomicOps[declExpressionIdx].Package = lastFromExpression.Package
		prgrm.CXAtomicOps[declExpressionIdx].OutputAdd(prgrm, auxTypeSigIdx)

		_, out := ast.ArgumentMake(prgrm, toExpressionOutputTypeSig.NameGid, lastFromCXLine.FileName, lastFromCXLine.LineSourceIndex)
		out.Package = lastFromExpression.Package
		outTypeSigIdx := ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, out)

		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0528.
		assignExprCXLine := ast.CXLineExpressionMake(prgrm, lastFromCXLine.FileName, lastFromCXLine.LineSourceIndex, lastFromCXLine.LineSourceTextGid)
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0529.
		assignExpr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity))
		assignExpressionIdx := assignExpr.Index

		prgrm.CXAtomicOps[assignExpressionIdx].Package = lastFromExpression.Package
		prgrm.CXAtomicOps[assignExpressionIdx].OutputAdd(prgrm, outTypeSigIdx)
		prgrm.CXAtomicOps[assignExpressionIdx].InputAdd(prgrm, auxTypeSigIdx)

		fromExprs = assignStructLiteralFields(prgrm, toExprs, fromExprs, auxName)
		// OBJMODEL: state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346.
		// Now a slice of objects, site S0530.
		fromExprs = append([]ast.CXExpression{*declExprCXLine, *declExpr}, fromExprs...)

		return append(fromExprs, *assignExprCXLine, *assignExpr)
	}
}

// ArrayLiteralAssignment handles array literals.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and array of the program.
//	toExprs - toExprs are the array of expressions that contains the data needed
//			  to construct the series of array literals.
//	fromExprs - fromExprs are the array of expressions that will contain the
//				series of array literal assignments.
func ArrayLiteralAssignment(prgrm *ast.CXProgram, toExprs []ast.CXExpression, fromExprs []ast.CXExpression) []ast.CXExpression {
	toExpression, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, 0)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0531.
	toExpressionOutput := prgrm.CXTypeSignatureFromArrayGet(toExpression.OutputsGet(prgrm)[0])

	for _, expr := range fromExprs {
		// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
		// Now an arena getter, site S0532.
		expression, err := prgrm.CXAtomicOpGet(expr.Index)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0533.
		expressionOutput := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0])
		var expressionOutputIdx ast.CXArgumentIndex
		if expressionOutput.Type == ast.TypeCXArgumentDeprecate {
			expressionOutputIdx = ast.CXArgumentIndex(expressionOutput.Meta)
		} else {
			CompileErrorStatementAdd(prgrm, "type is not type cx argument deprecate")
			return nil
		}

		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1639.
		prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).NameGid = toExpressionOutput.NameGid
		expressionOutput.NameGid = toExpressionOutput.NameGid
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1640.
		prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).DereferenceOperations = append(prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).DereferenceOperations, opcodetable.DerefArray)
	}

	return fromExprs
}

// ShortAssignment handles short assignments for ">>=","<<=",
// "+=","-=","*=","/=","%=","&=","^=","|=" and "&^=" operators.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and array of the program.
//	expr - the expression for the short assignment.
//	exprCXLine - the cx line or the line string of the short assignment expression.
//	toExprs - Contains the output cx arg to be added to the expression.
//	fromExprs - Contains the output cx arg to be added to the expression.
//	pkg - the package the expression belongs.
func ShortAssignment(prgrm *ast.CXProgram, expr *ast.CXExpression, exprCXLine *ast.CXExpression, toExprs []ast.CXExpression, fromExprs []ast.CXExpression, pkg *ast.CXPackage) []ast.CXExpression {
	if len(toExprs) == 0 || len(fromExprs) == 0 {
		CompileErrorStatementAdd(prgrm, "assignment without a target or a value")
		return nil
	}
	expressionIdx := expr.Index

	toExpression, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, len(toExprs)-1)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	fromExpressionIdx := fromExprs[len(fromExprs)-1].Index

	fromExpressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[fromExpressionIdx].Callee)

	// A side without a value, such as an identifier that does not exist.
	fromValues := prgrm.CXAtomicOps[fromExpressionIdx].OutputsGet(prgrm)
	// A call gives its declared results, #683.
	if fromExpressionOperator != nil {
		fromValues = fromExpressionOperator.OutputsGet(prgrm)
	}
	if len(toExpression.OutputsGet(prgrm)) == 0 || len(fromValues) == 0 {
		CompileErrorStatementAdd(prgrm, "a side of the assignment has no value")
		return nil
	}

	typeSig := toExpression.OutputsGet(prgrm)[0]

	prgrm.CXAtomicOps[expressionIdx].InputAdd(prgrm, ArgumentReadCopy(prgrm, typeSig))
	prgrm.CXAtomicOps[expressionIdx].OutputAdd(prgrm, typeSig)

	prgrm.CXAtomicOps[expressionIdx].Package = ast.CXPackageIndex(pkg.Index)

	if fromExpressionOperator == nil {
		typeSig := prgrm.CXAtomicOps[fromExpressionIdx].OutputsGet(prgrm)[0]
		prgrm.CXAtomicOps[expressionIdx].InputAdd(prgrm, typeSig)
	} else {
		// The result type of the call, i32 for len(s), or the operand type of
		// an operator such as add, #683.
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0536.
		fromResultTypeSig := getOutputType(prgrm, &fromExprs[len(fromExprs)-1])
		if fromResultTypeSig == nil {
			return nil
		}
		var typeSigIdx ast.CXTypeSignatureIndex
		if fromResultTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0537.
			fromResultArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(fromResultTypeSig.Meta))

			_, sym := ast.ArgumentMake(prgrm, temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix), CurrentFile, LineNo)
			sym.TypeSet(fromResultArg.Type)
			sym.Package = ast.CXPackageIndex(pkg.Index)
			sym.PreviouslyDeclared = true

			typeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, sym)
		} else if fromResultTypeSig.Type == ast.TypeAtomic || fromResultTypeSig.Type == ast.TypePointerAtomic {
			_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(fromResultTypeSig)
			newTypeSig.NameGid = temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
			newTypeSig.Package = ast.CXPackageIndex(pkg.Index)
			typeSigIdx = newTypeSig.Index
		} else {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return nil
		}

		prgrm.CXAtomicOps[fromExpressionIdx].OutputAdd(prgrm, typeSigIdx)
		prgrm.CXAtomicOps[expressionIdx].InputAdd(prgrm, typeSigIdx)
	}

	// The expressions before the target compute its index and run first, #665.
	indexExprs := toExprs[: len(toExprs)-1 : len(toExprs)-1]
	// A variable read is an input, and the expressions before it still run.
	if fromExpressionOperator == nil && len(prgrm.CXAtomicOps[fromExpressionIdx].OutputsGet(prgrm)) > 0 && len(prgrm.CXAtomicOps[fromExpressionIdx].InputsGet(prgrm)) == 0 {
		// OBJMODEL: state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346.
		// Now a slice of objects, site S0543.
		return append(append(indexExprs, fromExprs[:len(fromExprs)-1]...), *exprCXLine, *expr)
	}
	return append(append(indexExprs, fromExprs...), *exprCXLine, *expr)
}

// getOutputType tries to determine the expr's type that should be
// returned by a function call.
// This function is needed because CX has some standard library functions that return cxcore.TYPE_UNDEFINED
// arguments. In these cases, the output type depends on its input arguments' type. In the rest of
// the cases, we can simply use the function's return type.
func getOutputType(prgrm *ast.CXProgram, expr *ast.CXExpression) *ast.CXTypeSignature {
	return getOutputTypeAt(prgrm, expr, 0)
}

// getOutputTypeAt is getOutputType for the output at index of a call with
// several outputs.
func getOutputTypeAt(prgrm *ast.CXProgram, expr *ast.CXExpression, index int) *ast.CXTypeSignature {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0544.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	expressionOperatorOutputs := expressionOperator.OutputsGet(prgrm)
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0546.
	expressionOperatorOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expressionOperatorOutputs[index])
	if expressionOperatorOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0547.
		expressionOperatorOutputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionOperatorOutputTypeSig.Meta))

		if expressionOperatorOutputArg.Type != valuetypes.UNDEFINED {
			return expressionOperatorOutputTypeSig
		}
	} else {
		return expressionOperatorOutputTypeSig
	}

	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0548.
	expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])

	return expressionInputTypeSig
}

// ShortDeclarationAssignment handles short assignments for ":=" operators.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and array of the program.
//	pkg - the package the expression belongs.
//	toExprs - Contains the output cx arg to be added to the expression.
//	fromExprs - Contains the output cx arg to be added to the expression.
func shortDeclarationAssignment(prgrm *ast.CXProgram, pkg *ast.CXPackage, toExprs []ast.CXExpression, fromExprs []ast.CXExpression, outputIndex int) []ast.CXExpression {
	toExpression, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, 0)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	lastFromExpressionIdx := len(fromExprs) - 1
	fromExpressionIdx := fromExprs[lastFromExpressionIdx].Index
	fromExpressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[fromExpressionIdx].Callee)

	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S0550.
	expr := ast.AtomicOperatorExpressionMake(prgrm, nil)
	expressionIdx := expr.Index
	prgrm.CXAtomicOps[expressionIdx].Package = ast.CXPackageIndex(pkg.Index)
	// nil for an atomic output.
	var sym *ast.CXArgument

	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0552.
	toExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(toExpression.OutputsGet(prgrm)[0])

	fn, err := prgrm.CurrentFunctionGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	// Add name in fn.LocalVariables since its a new local declaration
	fn.LocalVariableNameAdd(toExpressionOutputTypeSig.NameGid)

	var typeSigIdx ast.CXTypeSignatureIndex
	if fromExpressionOperator == nil {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0553.
		fromExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(prgrm.CXAtomicOps[fromExpressionIdx].OutputsGet(prgrm)[0])
		var fromExpressionOutputArg *ast.CXArgument
		if fromExpressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0555.
			fromExpressionOutputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(fromExpressionOutputTypeSig.Meta))

			// then it's a literal
			_, sym = ast.ArgumentMake(prgrm, toExpressionOutputTypeSig.NameGid, CurrentFile, LineNo)
			sym.TypeSet(fromExpressionOutputArg.Type)
			// A function value, as h := p.f, takes its signature once ShortDeclarationComplete
			// resolves the value (skycoin-cx#895).
			if len(fromExpressionOutputArg.Fields) > 0 || fromExpressionOutputArg.Type == valuetypes.FUNC {
				// x := f().y, which ShortDeclarationComplete types from the field.
				sym.Type, sym.SizeBytes = valuetypes.IDENTIFIER, valuetypes.IDENTIFIER.Size()
			} else if fromExpressionOutputArg.Type == valuetypes.STRUCT && fromExpressionOutputArg.StructType != nil {
				// A struct literal value.
				shortDeclarationStructTypeSet(sym, valuetypes.STRUCT, fromExpressionOutputArg.StructType)
				sym.SizeBytes = fromExpressionOutputArg.SizeBytes
				if fromExpressionOutputArg.PassBy == opcodetable.PassByReference {
					// &T{...}
					shortDeclarationPointerSet(sym)
				}
			}
			sym.Package = ast.CXPackageIndex(pkg.Index)
			sym.PreviouslyDeclared = true

			typeSigIdx = ast.CXTypeSignatureOfCXArgAlloc(prgrm, sym)
		} else if t, ok := shortDeclarationPointerType(prgrm, fromExpressionOutputTypeSig); ok && fromExpressionOutputTypeSig.PassBy == opcodetable.PassByReference {
			// x := &p of a pointer p is a pointer to a pointer.
			_, sym = ast.ArgumentMake(prgrm, toExpressionOutputTypeSig.NameGid, CurrentFile, LineNo)
			sym.Type, sym.PointerTargetType, sym.SizeBytes, sym.StructType = t.typeCode, t.pointerTargetType, t.sizeBytes, t.structType
			sym.DeclarationSpecifiers, sym.Lengths = t.specs, t.lengths
			sym.Package = ast.CXPackageIndex(pkg.Index)
			sym.PreviouslyDeclared = true
			typeSigIdx = ast.CXTypeSignatureOfCXArgAlloc(prgrm, sym)
		} else if fromExpressionOutputTypeSig.Type == ast.TypeAtomic {
			_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(fromExpressionOutputTypeSig)
			newTypeSig.NameGid = toExpressionOutputTypeSig.NameGid
			typeSigIdx = newTypeSig.Index
		} else if fromExpressionOutputTypeSig.Type == ast.TypePointerAtomic {
			_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(fromExpressionOutputTypeSig)
			newTypeSig.NameGid = toExpressionOutputTypeSig.NameGid
			typeSigIdx = newTypeSig.Index
		} else {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return nil
		}

	} else {
		outTypeSig := getOutputTypeAt(prgrm, &fromExprs[lastFromExpressionIdx], outputIndex)
		if fromExprs[lastFromExpressionIdx].TypeArrayLiteral() {
			// The value of an array or slice literal has its type.
			outTypeSig = prgrm.CXTypeSignatureFromArrayGet(prgrm.CXAtomicOps[fromExpressionIdx].OutputsGet(prgrm)[0])
		}

		if outTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0564.
			outTypeArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outTypeSig.Meta))
			outType := outTypeArg.Type
			outTypeIsSlice := outTypeArg.SliceTyped()

			_, sym = ast.ArgumentMake(prgrm, toExpressionOutputTypeSig.NameGid, CurrentFile, LineNo)
			sym.TypeSet(outType)
			if outType == valuetypes.UNDEFINED && shortDeclarationOperatorChained(prgrm, fromExprs) {
				// x := a + b + c, which ShortDeclarationComplete types from the
				// operand a + b once that has its type.
				sym.Type, sym.SizeBytes = valuetypes.IDENTIFIER, valuetypes.IDENTIFIER.Size()
			}

			if fromExprs[lastFromExpressionIdx].TypeArrayLiteral() {
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0566.
				fromExpressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(prgrm.CXAtomicOps[fromExpressionIdx].InputsGet(prgrm)[0])
				var fromExpressionInputArg *ast.CXArgument
				if fromExpressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S0568.
					fromExpressionInputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(fromExpressionInputTypeSig.Meta))
				} else {
					CompileErrorStatementAdd(prgrm, "type is not cx argument deprecate")
					return nil
				}

				fromCXAtomicOpInputs := fromExpressionInputArg
				sym.SizeBytes = fromCXAtomicOpInputs.SizeBytes
				sym.Lengths = fromCXAtomicOpInputs.Lengths
			}
			resultTyped := shortDeclarationResultTyped(fromExprs[lastFromExpressionIdx], fromExpressionOperator, outTypeArg) || fromExprs[lastFromExpressionIdx].TypeArrayLiteral() && literalTypeCompound(outTypeArg)
			if resultTyped {
				// A declared result, as *str, []*T or [N][]T, gives its whole type.
				argumentTypeCopy(sym, outTypeArg)
			} else if outTypeIsSlice && len(outTypeArg.Lengths) > 1 {
				// A nested slice literal, [][]i32{{1}}, keeps every dimension.
				sym.Lengths = append([]valuetypes.Pointer(nil), outTypeArg.Lengths...)
				sym.DeclarationSpecifiers = append([]int(nil), outTypeArg.DeclarationSpecifiers...)
			} else if outTypeIsSlice {
				sym.Lengths = append([]valuetypes.Pointer{0}, sym.Lengths...)
				sym.DeclarationSpecifiers = append(sym.DeclarationSpecifiers, opcodetable.DeclarationSlice)
			} else if ast.CXArgumentTypeArrayAtomic(outTypeArg) || ast.CXArgumentTypePointerArrayAtomic(outTypeArg) {
				sym.Lengths = outTypeArg.Lengths
				sym.DeclarationSpecifiers = append([]int(nil), outTypeArg.DeclarationSpecifiers...)
				sym.PointerTargetType = outTypeArg.PointerTargetType
			} else if outTypeArg.StructType != nil && len(outTypeArg.Lengths) > 0 {
				// An array of structs.
				sym.Lengths = outTypeArg.Lengths
				sym.DeclarationSpecifiers = append([]int(nil), outTypeArg.DeclarationSpecifiers...)
			}
			if !resultTyped && outType == valuetypes.STRUCT && outTypeArg.StructType != nil {
				sym.StructType = outTypeArg.StructType
				sym.SizeBytes = outTypeArg.StructType.StructSizeGet(prgrm)
			}

			sym.Package = ast.CXPackageIndex(pkg.Index)
			sym.PreviouslyDeclared = true
			sym.Offset = outTypeArg.Offset

			typeSigIdx = ast.CXTypeSignatureOfCXArgAlloc(prgrm, sym)
		} else if outTypeSig.Type == ast.TypeAtomic || outTypeSig.Type == ast.TypeArrayAtomic || outTypeSig.Type == ast.TypeSliceAtomic || outTypeSig.Type == ast.TypeStruct || outTypeSig.Type == ast.TypePointerStruct || outTypeSig.Type == ast.TypePointerArrayAtomic || outTypeSig.Type == ast.TypePointerSliceAtomic {
			_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(outTypeSig)
			newTypeSig.NameGid = toExpressionOutputTypeSig.NameGid
			typeSigIdx = newTypeSig.Index
		} else if outTypeSig.Type == ast.TypePointerAtomic {
			// TODO: recheck if this should be pointer
			// or the atomic type its pointing to.
			_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(outTypeSig)
			newTypeSig.NameGid = toExpressionOutputTypeSig.NameGid
			typeSigIdx = newTypeSig.Index
		} else {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return nil
		}

	}

	// The declaration is at the name, where its errors point (#486), not at
	// the value or a result it copied its type from.
	if file, line, column := ast.CXArgumentDebugPosition(prgrm, toExpressionOutputTypeSig.ArgDetails); line > 0 {
		detailsGid := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugAlloc()
		details := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(detailsGid)
		details.FileName, details.FileLine, details.FileColumn = file, line, column
		prgrm.CXTypeSignatureFromArrayGet(typeSigIdx).ArgDetails = detailsGid
	}

	prgrm.CXAtomicOps[expressionIdx].OutputAdd(prgrm, typeSigIdx)

	// The type an atomic output gives its receivers is zero.
	var symType, symPointerTargetType valuetypes.Code
	var symSizeBytes valuetypes.Pointer
	if sym != nil {
		symType = sym.Type
		symPointerTargetType = sym.PointerTargetType
		symSizeBytes = sym.SizeBytes
		prgrm.CXArgUnlessNamedRelease(sym, typeSigIdx)
	}

	for _, toExpr := range toExprs {
		if toExpr.Type == ast.CXOperationTypeLine {
			continue
		}
		// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
		// Now an arena getter, site S0576.
		toExprAtomicOp, err := prgrm.CXAtomicOpGet(toExpr.Index)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0577.
		toExprAtomicOpOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(toExprAtomicOp.OutputsGet(prgrm)[0])
		var toExprAtomicOpOutputIdx ast.CXArgumentIndex
		if toExprAtomicOpOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			toExprAtomicOpOutputIdx = ast.CXArgumentIndex(toExprAtomicOpOutputTypeSig.Meta)
		} else {
			CompileErrorStatementAdd(prgrm, "type is not type cx argument deprecate")
			return nil
		}

		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1641.
		prgrm.CXArgGet(ast.CXArgumentIndex(toExprAtomicOpOutputIdx)).PreviouslyDeclared = true

		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1642.
		prgrm.CXArgGet(ast.CXArgumentIndex(toExprAtomicOpOutputIdx)).Type = symType
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1643.
		prgrm.CXArgGet(ast.CXArgumentIndex(toExprAtomicOpOutputIdx)).PointerTargetType = symPointerTargetType
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1644.
		prgrm.CXArgGet(ast.CXArgumentIndex(toExprAtomicOpOutputIdx)).SizeBytes = symSizeBytes
	}

	// OBJMODEL: state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346.
	// Now a slice of objects, site S0578.
	return append([]ast.CXExpression{*expr}, toExprs...)
}

func assignmentResolve(prgrm *ast.CXProgram, toExprs []ast.CXExpression, fromExprs []ast.CXExpression, toExpression *ast.CXAtomicOperator) []ast.CXExpression {
	lastFromExpressionIdx := len(fromExprs) - 1
	fromExpressionIdx := fromExprs[lastFromExpressionIdx].Index
	fromExpressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[fromExpressionIdx].Callee)

	toLastExpr, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, len(toExprs)-1)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	if fromExpressionOperator == nil {
		opIdx := prgrm.NativeFunctionInArrayAdd(ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity))
		prgrm.CXAtomicOps[fromExpressionIdx].Callee = opIdx

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0581.
		toExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(toExpression.OutputsGet(prgrm)[0])
		var toExpressionOutputIdx ast.CXArgumentIndex = -1
		if toExpressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			toExpressionOutputIdx = ast.CXArgumentIndex(toExpressionOutputTypeSig.Meta)
		} else if toExpressionOutputTypeSig.Type != ast.TypeAtomic && toExpressionOutputTypeSig.Type != ast.TypePointerAtomic {
			CompileErrorStatementAdd(prgrm, "type is not type cx argument deprecate")
			return nil
		}

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0582.
		fromExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(prgrm.CXAtomicOps[fromExpressionIdx].OutputsGet(prgrm)[0])
		if toExpressionOutputIdx == -1 {
			// A typed target, such as a package global, keeps its type.
		} else if fromExpressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0583.
			fromExpressionOutputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(fromExpressionOutputTypeSig.Meta))

			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1645.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).SizeBytes = fromExpressionOutputArg.SizeBytes
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1646.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = fromExpressionOutputArg.Type
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1647.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).PointerTargetType = fromExpressionOutputArg.PointerTargetType
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1648.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Lengths = fromExpressionOutputArg.Lengths
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1649.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).PassBy = fromExpressionOutputArg.PassBy
		} else if fromExpressionOutputTypeSig.Type == ast.TypeAtomic {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1650.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).SizeBytes = valuetypes.Code(fromExpressionOutputTypeSig.Meta).Size()
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1651.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.Code(fromExpressionOutputTypeSig.Meta)
		} else if fromExpressionOutputTypeSig.Type == ast.TypePointerAtomic {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1652.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).SizeBytes = valuetypes.Code(fromExpressionOutputTypeSig.Meta).Size()
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1653.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.POINTER
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1654.
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).PointerTargetType = valuetypes.Code(fromExpressionOutputTypeSig.Meta)
		} else if fromExpressionOutputTypeSig.Type == ast.TypeSliceAtomic {
			// f()[i] on a slice result reads an element.
			eltType := valuetypes.Code(prgrm.CXTypeSignatureArrayFromArrayGet(fromExpressionOutputTypeSig.Meta).Meta)
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).SizeBytes = eltType.Size()
			prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = eltType
		} else {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return nil
		}

		prgrm.CXAtomicOps[fromExpressionIdx].Inputs = prgrm.CXAtomicOps[fromExpressionIdx].Outputs

		prgrm.CXAtomicOps[fromExpressionIdx].Outputs = toLastExpr.Outputs

		return append(toExprs[:len(toExprs)-1], fromExprs...)
	} else {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0584.
		toExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(toExpression.OutputsGet(prgrm)[0])
		var toExpressionOutputIdx ast.CXArgumentIndex
		if assignmentTargetAccess(prgrm, toExpressionOutputTypeSig) {
			// An element or a field, as in a[i] = f(), keeps its type.
		} else if toExpressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			toExpressionOutputIdx = ast.CXArgumentIndex(toExpressionOutputTypeSig.Meta)

			fromExpressionOperatorOutputs := fromExpressionOperator.OutputsGet(prgrm)
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0585.
			fromExpressionOperatorOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(fromExpressionOperatorOutputs[0])
			if fromExpressionOperatorOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0586.
				fromCXAtomicOpOperatorOutput := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(fromExpressionOperatorOutputTypeSig.Meta))

				if fromExpressionOperator.BuiltIn() {
					// only assigning as if the operator had only one output defined
					if fromExpressionOperator.Opcode != opcodetable.OpIdentity {
						// it's a short variable declaration
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1655.
						prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).SizeBytes = fromCXAtomicOpOperatorOutput.SizeBytes
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1656.
						prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = fromCXAtomicOpOperatorOutput.Type
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1657.
						prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).PointerTargetType = fromCXAtomicOpOperatorOutput.PointerTargetType
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1658.
						prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Lengths = fromCXAtomicOpOperatorOutput.Lengths
					}

					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1659.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).PassBy = fromCXAtomicOpOperatorOutput.PassBy
				} else {
					// we'll delegate multiple-value returns to the 'expression' grammar rule
					// only assigning as if the operator had only one output defined
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1660.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).SizeBytes = fromCXAtomicOpOperatorOutput.SizeBytes
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1661.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = fromCXAtomicOpOperatorOutput.Type
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1662.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).PointerTargetType = fromCXAtomicOpOperatorOutput.PointerTargetType
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1663.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Lengths = fromCXAtomicOpOperatorOutput.Lengths
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1664.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).PassBy = fromCXAtomicOpOperatorOutput.PassBy
				}
			} else if fromExpressionOperatorOutputTypeSig.Type == ast.TypeAtomic {
				// only assigning as if the operator had only one output defined
				if fromExpressionOperator.BuiltIn() && fromExpressionOperator.Opcode != opcodetable.OpIdentity {
					// it's a short variable declaration
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1665.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.Code(fromExpressionOperatorOutputTypeSig.Meta)
				} else {
					// we'll delegate multiple-value returns to the 'expression' grammar rule
					// only assigning as if the operator had only one output defined
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1666.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.Code(fromExpressionOperatorOutputTypeSig.Meta)
				}
			} else if fromExpressionOperatorOutputTypeSig.Type == ast.TypePointerAtomic {
				// only assigning as if the operator had only one output defined
				if fromExpressionOperator.BuiltIn() && fromExpressionOperator.Opcode != opcodetable.OpIdentity {
					// it's a short variable declaration
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1667.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.Code(fromExpressionOperatorOutputTypeSig.Meta)
				} else {
					// we'll delegate multiple-value returns to the 'expression' grammar rule
					// only assigning as if the operator had only one output defined
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1668.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.POINTER
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1669.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).PointerTargetType = valuetypes.Code(fromExpressionOperatorOutputTypeSig.Meta)
				}
			} else if fromExpressionOperatorOutputTypeSig.Type == ast.TypeSliceAtomic {
				// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
				// Now an arena getter, site S0587.
				sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(fromExpressionOperatorOutputTypeSig.Meta)

				// only assigning as if the operator had only one output defined
				if fromExpressionOperator.BuiltIn() && fromExpressionOperator.Opcode != opcodetable.OpIdentity {
					// it's a short variable declaration
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1670.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.Code(sliceDetails.Meta)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1671.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Lengths = sliceDetails.Lengths
				} else {
					// we'll delegate multiple-value returns to the 'expression' grammar rule
					// only assigning as if the operator had only one output defined
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1672.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.Code(sliceDetails.Meta)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1673.
					prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Lengths = sliceDetails.Lengths
				}
			} else if fromExpressionOperatorOutputTypeSig.Type == ast.TypeStruct {
				// it's a short variable declaration
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S1674.
				prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)).Type = valuetypes.STRUCT
			} else if fromExpressionOperatorOutputTypeSig.Type == ast.TypePointerStruct {
				assignmentPointerStructTarget(prgrm, prgrm.CXArgGet(ast.CXArgumentIndex(toExpressionOutputIdx)), fromExpressionOperatorOutputTypeSig)
			} else if !typeSignatureCollection(fromExpressionOperatorOutputTypeSig) {
				CompileErrorStatementAdd(prgrm, "type is not known")
				return nil
			}
		} else if toExpressionOutputTypeSig.Type == ast.TypeAtomic || toExpressionOutputTypeSig.Type == ast.TypePointerAtomic {
			fromExpressionOperatorOutputs := fromExpressionOperator.OutputsGet(prgrm)
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0588.
			fromExpressionOperatorOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(fromExpressionOperatorOutputs[0])
			if fromExpressionOperatorOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0589.
				fromCXAtomicOpOperatorOutput := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(fromExpressionOperatorOutputTypeSig.Meta))
				// only assigning as if the operator had only one output defined
				if fromExpressionOperator.BuiltIn() && fromExpressionOperator.Opcode != opcodetable.OpIdentity {
					// it's a short variable declaration
					toExpressionOutputTypeSig.Meta = int(fromCXAtomicOpOperatorOutput.Type)
				} else {
					// we'll delegate multiple-value returns to the 'expression' grammar rule
					// only assigning as if the operator had only one output defined
					toExpressionOutputTypeSig.Meta = int(fromCXAtomicOpOperatorOutput.Type)
				}
			} else if fromExpressionOperatorOutputTypeSig.Type == ast.TypeAtomic {
				// only assigning as if the operator had only one output defined
				if fromExpressionOperator.BuiltIn() && fromExpressionOperator.Opcode != opcodetable.OpIdentity {
					// it's a short variable declaration
					toExpressionOutputTypeSig.Meta = fromExpressionOperatorOutputTypeSig.Meta
				} else {
					// we'll delegate multiple-value returns to the 'expression' grammar rule
					// only assigning as if the operator had only one output defined
					toExpressionOutputTypeSig.Meta = fromExpressionOperatorOutputTypeSig.Meta
				}
			} else if fromExpressionOperatorOutputTypeSig.Type == ast.TypePointerAtomic {
				// only assigning as if the operator had only one output defined
				if fromExpressionOperator.BuiltIn() && fromExpressionOperator.Opcode != opcodetable.OpIdentity {
					// it's a short variable declaration
					toExpressionOutputTypeSig.Meta = fromExpressionOperatorOutputTypeSig.Meta
				} else {
					// we'll delegate multiple-value returns to the 'expression' grammar rule
					// only assigning as if the operator had only one output defined
					toExpressionOutputTypeSig.Meta = fromExpressionOperatorOutputTypeSig.Meta
				}
			} else {
				CompileErrorStatementAdd(prgrm, "type is not known")
				return nil
			}
		} else {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return nil
		}

		prgrm.CXAtomicOps[fromExpressionIdx].Outputs = toLastExpr.Outputs

		return append(toExprs[:len(toExprs)-1], fromExprs...)
	}
}

// checkIfFunctionCallNeedsAnOutput records an error and returns true when the
// value assigned is a call of a function without outputs.
func checkIfFunctionCallNeedsAnOutput(prgrm *ast.CXProgram, fromExpressionOperator *ast.CXFunction, toExpression *ast.CXAtomicOperator) bool {
	fromExpressionOperatorOutputs := fromExpressionOperator.OutputsGet(prgrm)

	// Checking if we're trying to assign stuff from a function call
	// And if that function call actually returns something. If not, throw an error.
	if fromExpressionOperator != nil && len(fromExpressionOperatorOutputs) == 0 {
		toExpressionOutputs := toExpression.OutputsGet(prgrm)
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0590.
		toExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(toExpressionOutputs[0])

		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeAssignOutputlessOperator, toExpressionOutputTypeSig.ArgDetails, ast.CompileErrorOperands{})
		return true
	}
	return false
}

// Assignment handles assignment statements with different operators,
// like =, :=, +=, *=.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and array of the program.
//	toExprs, fromExprs - array of expressions where the assignment
//			  		  	 expression will be added.
//	assignOp - the assignment operator, "=", ":=", ">>=","<<=",
//			   "+=","-=","*=","/=","%=","&=","^=", and "|=".
func Assignment(prgrm *ast.CXProgram, toExprs []ast.CXExpression, assignOp CXOperatorSymbolText, fromExprs []ast.CXExpression) []ast.CXExpression {
	if len(toExprs) == 0 || len(fromExprs) == 0 {
		CompileErrorStatementAdd(prgrm, "assignment without a target or a value")
		return nil
	}
	toExpression, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, 0)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	lastFromExpressionIdx := len(fromExprs) - 1
	fromExpressionIdx := fromExprs[lastFromExpressionIdx].Index
	fromExpressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[fromExpressionIdx].Callee)

	// A target that does not exist, such as pkg.x of a package whose import
	// failed, has its error already, and only a computed value is kept.
	if target, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, len(toExprs)-1); err == nil && len(target.OutputsGet(prgrm)) == 0 && functionInvalid(prgrm, prgrm.CxIrState.CxIrStateFunctionGetOrNil(target.Callee)) {
		if fromExpressionOperator == nil {
			return nil
		}
		return fromExprs
	}

	// A target with no value, such as one after a syntax error.
	if len(toExpression.OutputsGet(prgrm)) == 0 {
		CompileErrorStatementAdd(prgrm, "the left side of the assignment is not a variable")
		if fromExpressionOperator == nil {
			return nil
		}
		return fromExprs
	}

	if checkIfFunctionCallNeedsAnOutput(prgrm, fromExpressionOperator, toExpression) {
		// The call stays as a statement, so the errors after it are found too.
		if assignOp != ":=" {
			return fromExprs
		}
		// y := noout() still declares y, as a placeholder, so its uses are no errors.
		target := prgrm.CXTypeSignatureFromArrayGet(toExpression.OutputsGet(prgrm)[0])
		file, line := ast.CXArgumentDebugFileGidLine(prgrm, target.ArgDetails)
		_, declarator := ast.ArgumentMake(prgrm, target.NameGid, file, line)
		placeholder := declarationSpecifiersPlaceholder(prgrm, file, line)
		placeholder.Type = valuetypes.INVALID
		return append(LocalDeclare(prgrm, declarator, placeholder, nil, false), fromExprs...)
	}

	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S0592.
	exprCXLine := CXLineExpressionCurrentMake(prgrm)
	switch assignOp {
	case ":=":
		shortDeclExprs := shortDeclarationAssignment(prgrm, pkg, toExprs, fromExprs, 0)
		// OBJMODEL: state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346.
		// Now a slice of objects, site S0593.
		toExprs = append([]ast.CXExpression{*exprCXLine}, shortDeclExprs...)
	case ">>=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0594.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpBitshr))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "<<=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0595.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpBitshl))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "+=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0596.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpAdd))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "-=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0597.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpSub))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "*=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0598.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpMul))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "/=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0599.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpDiv))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "%=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0600.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpMod))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "&=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0601.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpBitand))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "^=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0602.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpBitxor))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "|=":
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S0603.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpBitor))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	case "&^=":
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpBitclear))
		return ShortAssignment(prgrm, expr, exprCXLine, toExprs, fromExprs, pkg)
	}

	declarationCount := len(toExprs) - 1
	// x := f().y reads the result of f, so the declaration moves after the call.
	valueRead := fromExpressionOperator == nil && expressionsCount(fromExprs) > 1
	exprs := assignmentResolve(prgrm, toExprs, fromExprs, toExpression)
	if assignOp == ":=" && (valueRead || methodCallFound(fromExprs) || shortDeclarationOperatorChained(prgrm, fromExprs) && shortDeclarationUntyped(prgrm, toExprs)) {
		exprs = shortDeclarationAfterMethodCalls(exprs, declarationCount)
	}
	return exprs
}

// ShortDeclarationShare marks the declarations exprs make for the names
// targets of a := with more than one name, so each assigns a variable the
// same scope already has, and only a := with no new name is an error.
func ShortDeclarationShare(prgrm *ast.CXProgram, targets [][]ast.CXExpression, exprs []ast.CXExpression) {
	var names []stringpool.StringGid
	for _, target := range targets {
		op, err := prgrm.CXAtomicOpFromExpressionsGet(target, len(target)-1)
		if err != nil || prgrm.CxIrState.CxIrStateFunctionGetOrNil(op.Callee) != nil || len(op.OutputsGet(prgrm)) != 1 {
			continue
		}
		names = append(names, prgrm.CXTypeSignatureFromArrayGet(op.OutputsGet(prgrm)[0]).NameGid)
	}
	last := -1
	for i := range exprs {
		if len(names) == 0 {
			break
		}
		if exprs[i].Type == ast.CXOperationTypeLine || exprs[i].ExpressionType != ast.CXExpressionTypeUnused {
			continue
		}
		op := &prgrm.CXAtomicOps[exprs[i].Index]
		if prgrm.CxIrState.CxIrStateFunctionGetOrNil(op.Callee) != nil || len(op.InputsGet(prgrm)) != 0 || len(op.OutputsGet(prgrm)) != 1 {
			continue
		}
		if prgrm.CXTypeSignatureFromArrayGet(op.OutputsGet(prgrm)[0]).NameGid != names[0] {
			continue
		}
		exprs[i].ExpressionType = ast.CXExpressionTypeShortDeclarationShared
		last = i
		names = names[1:]
	}
	if last >= 0 {
		exprs[last].ExpressionType = ast.CXExpressionTypeShortDeclarationSharedLast
	}
}

// methodCallFound reports whether exprs hold a method call.
func methodCallFound(exprs []ast.CXExpression) bool {
	for _, expr := range exprs {
		if expr.TypeMethodCall() {
			return true
		}
	}
	return false
}

// shortDeclarationAfterMethodCalls moves the declaration of a := to just
// before its assignment, which ShortDeclarationComplete types from it.
func shortDeclarationAfterMethodCalls(exprs []ast.CXExpression, declarationCount int) []ast.CXExpression {
	last := len(exprs) - 1
	if declarationCount <= 0 || declarationCount > last {
		return exprs
	}
	reordered := make([]ast.CXExpression, 0, len(exprs))
	reordered = append(reordered, exprs[declarationCount:last]...)
	reordered = append(reordered, exprs[:declarationCount]...)
	return append(reordered, exprs[last])
}

// AssignmentStatement is Assignment for an assignment statement. A method
// call assigned with = writes its result to the target, with no copy.
func AssignmentStatement(prgrm *ast.CXProgram, toExprs []ast.CXExpression, assignOp CXOperatorSymbolText, fromExprs []ast.CXExpression) []ast.CXExpression {
	if len(toExprs) == 0 || len(fromExprs) == 0 {
		CompileErrorStatementAdd(prgrm, "assignment without a target or a value")
		return nil
	}
	if assignOp == "=" {
		if callExprs := MethodCallStatement(prgrm, fromExprs); len(callExprs) < len(fromExprs) {
			toLastExpr, err := prgrm.CXAtomicOpFromExpressionsGet(toExprs, len(toExprs)-1)
			if err != nil {
				CompileErrorStatementFailureAdd(prgrm, err)
				return nil
			}
			prgrm.CXAtomicOps[callExprs[len(callExprs)-1].Index].Outputs = toLastExpr.Outputs
			return append(toExprs[:len(toExprs)-1], callExprs...)
		}
	}
	return Assignment(prgrm, toExprs, assignOp, fromExprs)
}

// MultipleValueName returns a new name for the variable that holds one value
// of a multiple assignment.
func MultipleValueName(prgrm *ast.CXProgram) stringpool.StringGid {
	return temporaryVariableNameGenerate(prgrm, opcodetable.MultipleValuePrefix)
}

// MultipleValueRead returns the expressions that read the variable name.
func MultipleValueRead(prgrm *ast.CXProgram, multipleValueName stringpool.StringGid) []ast.CXExpression {
	return primaryIdentifierExpressions(prgrm, multipleValueName)
}

// MultipleAssignmentCall assigns the outputs of the call that ends value to
// targets, as in a, b = f() and a, b := f().
func MultipleAssignmentCall(prgrm *ast.CXProgram, targets [][]ast.CXExpression, assignOp CXOperatorSymbolText, sourceExpressions []ast.CXExpression) []ast.CXExpression {
	if len(sourceExpressions) == 0 || len(targets) == 0 {
		CompileErrorStatementAdd(prgrm, "assignment without a target or a value")
		return nil
	}
	if sourceExpressions[len(sourceExpressions)-1].Type != ast.CXOperationTypeLine && len(sourceExpressions) >= 2 && sourceExpressions[len(sourceExpressions)-2].TypeMethodCall() {
		return multipleAssignmentMethodCall(prgrm, targets, assignOp, sourceExpressions)
	}
	callIdx := sourceExpressions[len(sourceExpressions)-1].Index
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[callIdx].Callee)
	valueCount := 1
	if operator != nil && len(prgrm.CXAtomicOps[callIdx].OutputsGet(prgrm)) == 0 {
		valueCount = len(operator.OutputsGet(prgrm))
	}
	if valueCount != len(targets) {
		prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeAssignmentCount, CurrentFile, LineNo, ast.CompileErrorOperands{int64(len(targets)), int64(valueCount)})
		if assignOp == ":=" {
			return ShortDeclarationTargetsInvalid(prgrm, targets)
		}
		return nil
	}

	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	var assignmentExpressions []ast.CXExpression
	if assignOp == ":=" {
		assignmentExpressions = append(assignmentExpressions, *CXLineExpressionCurrentMake(prgrm))
	}
	for i, target := range targets {
		if assignOp == ":=" {
			declExprs := shortDeclarationAssignment(prgrm, pkg, target, sourceExpressions, i)
			if len(declExprs) == 0 {
				return nil
			}
			assignmentExpressions = append(assignmentExpressions, declExprs[0])
		} else {
			assignmentExpressions = append(assignmentExpressions, target[:len(target)-1]...)
		}
		targetOp, err := prgrm.CXAtomicOpFromExpressionsGet(target, len(target)-1)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}
		if len(targetOp.OutputsGet(prgrm)) == 0 {
			CompileErrorStatementAdd(prgrm, "the left side of the assignment is not a variable")
			return nil
		}
		prgrm.CXAtomicOps[callIdx].OutputAdd(prgrm, targetOp.OutputsGet(prgrm)[0])
	}
	return append(assignmentExpressions, sourceExpressions...)
}

// multipleAssignmentMethodCall gives a method call one result variable per
// target, which MethodCallResolve types, and assigns each to its target.
func multipleAssignmentMethodCall(prgrm *ast.CXProgram, targets [][]ast.CXExpression, assignOp CXOperatorSymbolText, sourceExpressions []ast.CXExpression) []ast.CXExpression {
	callOp := &prgrm.CXAtomicOps[sourceExpressions[len(sourceExpressions)-2].Index]
	readOp := &prgrm.CXAtomicOps[sourceExpressions[len(sourceExpressions)-1].Index]
	if len(readOp.OutputsGet(prgrm)) == 0 {
		CompileErrorStatementAdd(prgrm, "a method call without a result")
		return nil
	}
	names := []stringpool.StringGid{prgrm.CXTypeSignatureFromArrayGet(readOp.OutputsGet(prgrm)[0]).NameGid}
	for len(names) < len(targets) {
		names = append(names, methodCallResultAdd(prgrm, callOp))
	}
	assignmentExpressions := append([]ast.CXExpression(nil), sourceExpressions[:len(sourceExpressions)-1]...)
	for i, target := range targets {
		assignmentExpressions = append(assignmentExpressions, AssignmentStatement(prgrm, target, assignOp, primaryIdentifierExpressions(prgrm, names[i]))...)
	}
	return assignmentExpressions
}

// assignmentPointerStructTarget types the target of x = f() where f returns
// the *T of sig.
func assignmentPointerStructTarget(prgrm *ast.CXProgram, target *ast.CXArgument, sig *ast.CXTypeSignature) {
	target.Type = valuetypes.POINTER
	target.PointerTargetType = valuetypes.STRUCT
	target.StructType = prgrm.CXTypeSignatureStructFromArrayGet(sig.Meta).StructType
	target.SizeBytes = valuetypes.PointerSizeBytes
}

// expressionsCount returns the number of expressions in exprs that are not
// lines.
func expressionsCount(exprs []ast.CXExpression) int {
	count := 0
	for _, expr := range exprs {
		if expr.Type != ast.CXOperationTypeLine {
			count++
		}
	}
	return count
}

// shortDeclarationOperatorChained reports whether the value exprs of a := is
// an operator of the value of another expression, as a + b + c is, whose type
// is not known until that expression has its type.
func shortDeclarationOperatorChained(prgrm *ast.CXProgram, exprs []ast.CXExpression) bool {
	if expressionsCount(exprs) < 2 || exprs[len(exprs)-1].Type == ast.CXOperationTypeLine {
		return false
	}
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[exprs[len(exprs)-1].Index].Callee)
	return operator != nil && ast.OpcodeOperator(operator.Opcode)
}

// shortDeclarationUntyped reports whether the declaration of a :=, the first
// expression of toExprs after its line, waits for ShortDeclarationComplete to
// give it a type.
func shortDeclarationUntyped(prgrm *ast.CXProgram, toExprs []ast.CXExpression) bool {
	for _, expr := range toExprs {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		outputs := prgrm.CXAtomicOps[expr.Index].OutputsGet(prgrm)
		if len(outputs) == 0 {
			return false
		}
		sig := prgrm.CXTypeSignatureFromArrayGet(outputs[0])
		return sig.Type == ast.TypeCXArgumentDeprecate && prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta)).Type == valuetypes.IDENTIFIER
	}
	return false
}

// shortDeclarationResultTyped reports whether outArg, the result x := f()
// declares x from, is a declared result of a function, with no indexes or
// fields, whose whole type x takes.
func shortDeclarationResultTyped(from ast.CXExpression, operator *ast.CXFunction, outArg *ast.CXArgument) bool {
	if operator == nil || operator.BuiltIn() || from.TypeArrayLiteral() || outArg.Type == valuetypes.UNDEFINED {
		return false
	}
	return len(outArg.Indexes) == 0 && len(outArg.Fields) == 0 && len(outArg.DereferenceOperations) == 0
}

// argumentTypeCopy gives dst the type of src, with its own slices.
func argumentTypeCopy(dst, src *ast.CXArgument) {
	dst.Type, dst.PointerTargetType, dst.SizeBytes = src.Type, src.PointerTargetType, src.SizeBytes
	dst.Lengths = append([]valuetypes.Pointer(nil), src.Lengths...)
	dst.DeclarationSpecifiers = append([]int(nil), src.DeclarationSpecifiers...)
	dst.StructType, dst.PassBy = src.StructType, src.PassBy
}

// typeSignatureCollection reports whether sig is an array or slice, or a
// pointer to one, whose target takes its type from its declaration.
func typeSignatureCollection(sig *ast.CXTypeSignature) bool {
	switch sig.Type {
	case ast.TypeArrayAtomic, ast.TypePointerArrayAtomic, ast.TypePointerSliceAtomic:
		return true
	}
	return false
}

// assignmentTargetAccess reports whether sig, the target of an assignment,
// is an index or a field access, as a[i] and s.f are.
func assignmentTargetAccess(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) bool {
	if sig.Type != ast.TypeCXArgumentDeprecate {
		return false
	}
	arg := prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta))
	return len(arg.Indexes) > 0 || len(arg.Fields) > 0
}

// ShortDeclarationTargetsInvalid declares each target of a := whose values
// do not match it as a types.INVALID local, so its uses report nothing more.
// A target that names a variable of the function already is left alone, as
// := assigns it in Go (https://go.dev/ref/spec#Short_variable_declarations).
func ShortDeclarationTargetsInvalid(prgrm *ast.CXProgram, targets [][]ast.CXExpression) []ast.CXExpression {
	fn, err := prgrm.CurrentFunctionGet()
	if err != nil {
		return nil
	}
	var targetExpressions []ast.CXExpression
	for _, target := range targets {
		last := len(target) - 1
		if last < 0 || target[last].Type == ast.CXOperationTypeLine {
			continue
		}
		expression := &prgrm.CXAtomicOps[target[last].Index]
		outputs := expression.OutputsGet(prgrm)
		if prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee) != nil || len(outputs) != 1 || len(expression.InputsGet(prgrm)) > 0 {
			continue
		}
		sig := prgrm.CXTypeSignatureFromArrayGet(outputs[0])
		if fn.LocalVariableDeclared(sig.NameGid) || functionParameterNamed(prgrm, fn, sig.NameGid) {
			continue
		}
		file, line := ast.CXArgumentDebugFileGidLine(prgrm, sig.ArgDetails)
		_, declarator := ast.ArgumentMake(prgrm, sig.NameGid, file, line)
		targetExpressions = append(targetExpressions, LocalDeclare(prgrm, declarator, declarationSpecifiersMissing(prgrm, file, line), nil, false)...)
	}
	return targetExpressions
}

// functionParameterNamed reports whether fn has a parameter or result named
// name.
func functionParameterNamed(prgrm *ast.CXProgram, fn *ast.CXFunction, parameterName stringpool.StringGid) bool {
	for _, sigIdx := range append(append([]ast.CXTypeSignatureIndex(nil), fn.InputsGet(prgrm)...), fn.OutputsGet(prgrm)...) {
		if prgrm.CXTypeSignatureFromArrayGet(sigIdx).NameGid == parameterName {
			return true
		}
	}
	return false
}

// ExpressionsDeclareInvalid reports whether exprs end in the declaration of
// a types.INVALID placeholder, as ShortDeclarationTargetsInvalid makes.
func ExpressionsDeclareInvalid(prgrm *ast.CXProgram, exprs []ast.CXExpression) bool {
	last := len(exprs) - 1
	if last < 0 || exprs[last].Type == ast.CXOperationTypeLine {
		return false
	}
	expression := &prgrm.CXAtomicOps[exprs[last].Index]
	outputs := expression.OutputsGet(prgrm)
	return prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee) == nil && len(expression.InputsGet(prgrm)) == 0 && len(outputs) == 1 && typeSignatureInvalid(prgrm, prgrm.CXTypeSignatureFromArrayGet(outputs[0]))
}
