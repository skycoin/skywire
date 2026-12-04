package astbuild

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// SliceLiteralExpression handles literal expressions by converting it to a series of `append` expressions.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//	 typeCode - type code of the slice.
//	 exprs - array of expressions that make up the slice literal expression.
func SliceLiteralExpression(prgrm *ast.CXProgram, typeCode valuetypes.Code, exprs []ast.CXExpression) []ast.CXExpression {
	return sliceLiteralExpressionOf(prgrm, typeCode, nil, nil, exprs)
}

// sliceLiteralSetType gives arg the element type of a slice literal, the
// struct strct when it is set, or the type of template when that is set.
// Only a declaration names the struct type and the dimensions of template.
func sliceLiteralSetType(prgrm *ast.CXProgram, arg *ast.CXArgument, typeCode valuetypes.Code, strct *ast.CXStruct, template *ast.CXArgument, declaration bool) {
	if template != nil {
		arg.Type, arg.PointerTargetType = template.Type, template.PointerTargetType
		arg.StructType, arg.Size = template.StructType, template.Size
		if declaration {
			arg.DeclarationSpecifiers = append(arg.DeclarationSpecifiers, template.DeclarationSpecifiers...)
			arg.Lengths = append(arg.Lengths, template.Lengths...)
		} else {
			// A use of the slice, which an array literal gives its own lengths.
			arg.Lengths = append([]valuetypes.Pointer{0}, template.Lengths...)
		}
		return
	}
	if strct == nil {
		arg.TypeSet(typeCode)
		return
	}
	arg.Type = valuetypes.STRUCT
	arg.StructType = strct
	arg.Size = strct.StructSizeGet(prgrm)
	if declaration {
		arg.DeclarationSpecifiers = append(arg.DeclarationSpecifiers, opcodetable.DeclarationStruct)
	}
}

// sliceLiteralExpressionOf is SliceLiteralExpression for elements of type
// typeCode, or of the struct strct when it is set.
func sliceLiteralExpressionOf(prgrm *ast.CXProgram, typeCode valuetypes.Code, strct *ast.CXStruct, template *ast.CXArgument, exprs []ast.CXExpression) []ast.CXExpression {
	var literalExpressions []ast.CXExpression

	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	symName := temporaryVariableNameGenerate(prgrm, opcodetable.SliceLiteralPrefix)

	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S0980.
	slcVarExprCXLine := CXLineExpressionCurrentMake(prgrm)
	// adding the declaration
	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S0981.
	slcVarExpr := ast.AtomicOperatorExpressionMake(prgrm, nil)
	slcVarExprAtomicOpIdx := slcVarExpr.Index

	prgrm.CXAtomicOps[slcVarExprAtomicOpIdx].Package = ast.CXPackageIndex(pkg.Index)
	_, slcVar := ast.ArgumentMake(prgrm, symName, CurrentFile, LineNo)
	sliceLiteralSetType(prgrm, slcVar, typeCode, strct, template, true)
	slcVar = DeclarationSpecifiers(slcVar, []valuetypes.Pointer{0}, opcodetable.DeclarationSlice)
	slcVar.Package = ast.CXPackageIndex(pkg.Index)
	slcVar.PreviouslyDeclared = true

	typeSigIdx := ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, slcVar)
	prgrm.CXAtomicOps[slcVarExprAtomicOpIdx].OutputAdd(prgrm, typeSigIdx)

	literalExpressions = append(literalExpressions, *slcVarExprCXLine, *slcVarExpr)

	var endPointsCounter int
	for i, expr := range exprs {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
		// Now an arena getter, site S0984.
		exprAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}
		exprAtomicOpOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(exprAtomicOp.Callee)

		exprCXLine, _ := prgrm.PreviousCXLineGet(exprs, i)

		if expr.TypeArrayLiteral() {
			expr.ExpressionType = ast.CXExpressionTypeUnused
			if exprAtomicOpOperator == nil && len(exprAtomicOp.OutputsGet(prgrm)) == 0 {
				// An element with no value, such as T{} in a []i32.
				prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeInvalidExpression, CurrentFile, LineNo, ast.CompileErrorOperands{})
				continue
			}

			_, symInp := ast.ArgumentMake(prgrm, symName, CurrentFile, LineNo)
			sliceLiteralSetType(prgrm, symInp, typeCode, strct, template, false)
			symInp.Package = ast.CXPackageIndex(pkg.Index)
			// The slice the element is appended to is at the element, where the type
			// errors of the append print.
			if exprCXLine.LineNumber > 0 && symInp.ArgDetails != ast.CXArgumentDebugGidNil {
				details := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(symInp.ArgDetails)
				details.FileName, details.FileLine, details.FileColumn = exprCXLine.FileName, exprCXLine.LineNumber, exprCXLine.LineColumn
			}

			_, symOut := ast.ArgumentMake(prgrm, symName, CurrentFile, LineNo)
			sliceLiteralSetType(prgrm, symOut, typeCode, strct, template, false)
			symOut.Package = ast.CXPackageIndex(pkg.Index)

			endPointsCounter++

			// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
			// Now a constructor call, site S0988.
			symExprExprCXLine := CXLineExpressionCurrentMake(prgrm)
			// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
			// Now a constructor call, site S0989.
			symExpr := ast.AtomicOperatorExpressionMake(prgrm, nil)
			symExprAtomicOpIdx := symExpr.Index

			prgrm.CXAtomicOps[symExprAtomicOpIdx].Package = ast.CXPackageIndex(pkg.Index)
			typeSigIdx := ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, symOut)
			prgrm.CXAtomicOps[symExprAtomicOpIdx].OutputAdd(prgrm, typeSigIdx)

			if exprAtomicOpOperator == nil {
				// then it's a literal
				opIdx := prgrm.NativeFunctionInArrayAdd(ast.NativeFunctionOf(prgrm, opcodetable.OpAppend))
				prgrm.CXAtomicOps[symExprAtomicOpIdx].Callee = opIdx

				prgrm.CXAtomicOps[symExprAtomicOpIdx].Inputs = nil
				typeSigIdx := ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, symInp)
				prgrm.CXAtomicOps[symExprAtomicOpIdx].InputAdd(prgrm, typeSigIdx)
				prgrm.CXAtomicOps[symExprAtomicOpIdx].Inputs.Fields = append(prgrm.CXAtomicOps[symExprAtomicOpIdx].Inputs.Fields, exprAtomicOp.Outputs.Fields...)
			} else {
				// We need to create a temporary variable to hold the result of the
				// nested expressions. Then use that variable as part of the slice literal.

				if len(exprAtomicOp.OutputsGet(prgrm)) == 0 && len(exprAtomicOpOperator.OutputsGet(prgrm)) == 0 {
					outputlessCallInvalidate(prgrm, exprAtomicOp, exprAtomicOpOperator, exprCXLine.FileName, exprCXLine.LineNumber)
				}
				outTypeSig := getOutputType(prgrm, &expr)
				if outputs := exprAtomicOp.OutputsGet(prgrm); len(outputs) > 0 {
					// A nested slice literal, whose output has its full type.
					outTypeSig = prgrm.CXTypeSignatureFromArrayGet(outputs[0])
				}
				var outArg *ast.CXArgument
				var outTypeSigIdx ast.CXTypeSignatureIndex
				if outTypeSig.Type == ast.TypeCXArgumentDeprecate {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S0993.
					outArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outTypeSig.Meta))

					_, out := ast.ArgumentMake(prgrm, temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix), exprCXLine.FileName, exprCXLine.LineNumber)
					out.TypeSet(outArg.Type)
					out.DeclarationSpecifiers = append(out.DeclarationSpecifiers[:0], outArg.DeclarationSpecifiers...)
					out.Lengths = outArg.Lengths
					out.PointerTargetType = outArg.PointerTargetType
					out.StructType = outArg.StructType
					out.Size = outArg.Size
					out.PreviouslyDeclared = true
					out.Package = ast.CXPackageIndex(pkg.Index)

					outTypeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, out)
				} else if outTypeSig.Type == ast.TypeAtomic || outTypeSig.Type == ast.TypePointerAtomic {
					_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(outTypeSig)
					newTypeSig.NameGid = temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
					newTypeSig.Package = ast.CXPackageIndex(pkg.Index)
					outTypeSigIdx = newTypeSig.Index
				} else if outTypeSig.Type == ast.TypeSliceAtomic {
					arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(outTypeSig.Meta)
					_, out := ast.ArgumentMake(prgrm, temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix), exprCXLine.FileName, exprCXLine.LineNumber)
					out.TypeSet(valuetypes.Code(arrDetails.Meta))
					out.DeclarationSpecifiers = declarationSpecifiersSlice(len(arrDetails.Lengths))
					out.Lengths = arrDetails.Lengths
					out.PreviouslyDeclared = true
					out.Package = ast.CXPackageIndex(pkg.Index)
					outTypeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, out)
				} else if outTypeSig.Type == ast.TypeArrayAtomic {
					// An array literal element of a slice of arrays, as in [][2]i32{{1, 2}}.
					arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(outTypeSig.Meta)
					_, out := ast.ArgumentMake(prgrm, temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix), exprCXLine.FileName, exprCXLine.LineNumber)
					out.TypeSet(valuetypes.Code(arrDetails.Meta))
					out = DeclarationSpecifiers(out, arrDetails.Lengths, opcodetable.DeclarationArray)
					out.PreviouslyDeclared = true
					out.Package = ast.CXPackageIndex(pkg.Index)
					outTypeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, out)
				} else {
					CompileErrorStatementAdd(prgrm, "type is not known")
					return nil
				}

				// AtomicOperatorExpressionMake above may have grown CXAtomicOps, so refetch.
				// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
				// Now an arena getter, site S0999.
				exprAtomicOp, err = prgrm.CXAtomicOpGet(expr.Index)
				if err != nil {
					CompileErrorStatementFailureAdd(prgrm, err)
					return nil
				}

				exprAtomicOp.Outputs = nil

				exprAtomicOp.OutputAdd(prgrm, outTypeSigIdx)

				literalExpressions = append(literalExpressions, expr)
				opIdx := prgrm.NativeFunctionInArrayAdd(ast.NativeFunctionOf(prgrm, opcodetable.OpAppend))
				prgrm.CXAtomicOps[symExprAtomicOpIdx].Callee = opIdx

				prgrm.CXAtomicOps[symExprAtomicOpIdx].Inputs = nil
				typeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, symInp)
				prgrm.CXAtomicOps[symExprAtomicOpIdx].InputAdd(prgrm, typeSigIdx)
				prgrm.CXAtomicOps[symExprAtomicOpIdx].InputAdd(prgrm, outTypeSigIdx)
			}
			literalExpressions = append(literalExpressions, *symExprExprCXLine, *symExpr)
		} else {
			literalExpressions = append(literalExpressions, expr)
		}
	}

	symNameOutput := temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)

	_, symOutput := ast.ArgumentMake(prgrm, symNameOutput, CurrentFile, LineNo)
	sliceLiteralSetType(prgrm, symOutput, typeCode, strct, template, true)
	symOutput = DeclarationSpecifiers(symOutput, []valuetypes.Pointer{0}, opcodetable.DeclarationSlice)
	symOutput.Package = ast.CXPackageIndex(pkg.Index)
	symOutput.PreviouslyDeclared = true

	_, symInput := ast.ArgumentMake(prgrm, symName, CurrentFile, LineNo)
	sliceLiteralSetType(prgrm, symInput, typeCode, strct, template, false)
	symInput.Package = ast.CXPackageIndex(pkg.Index)

	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1004.
	symExprExprCXLine := CXLineExpressionCurrentMake(prgrm)
	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1005.
	symExpr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity))
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S1006.
	symExprAtomicOp, err := prgrm.CXAtomicOpGet(symExpr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	symExprAtomicOp.Package = ast.CXPackageIndex(pkg.Index)
	typeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, symOutput)
	symExprAtomicOp.OutputAdd(prgrm, typeSigIdx)
	typeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, symInput)
	symExprAtomicOp.InputAdd(prgrm, typeSigIdx)

	// marking the output so multidimensional arrays identify the expressions
	symExpr.ExpressionType = ast.CXExpressionTypeArrayLiteral
	literalExpressions = append(literalExpressions, *symExprExprCXLine, *symExpr)

	return literalExpressions
}

// SliceLiteralElement marks the last expression of one slice literal element.
// An element with no expressions, T{}, gets an expression with no output. A
// column above 0 puts a line at line and column, where the element starts,
// before the last expression, and the append of the element takes it.
func SliceLiteralElement(prgrm *ast.CXProgram, element []ast.CXExpression, line int, column int) []ast.CXExpression {
	if len(element) == 0 {
		element = []ast.CXExpression{*ast.AtomicOperatorExpressionMake(prgrm, nil)}
	}
	last := len(element) - 1
	element[last].ExpressionType = ast.CXExpressionTypeArrayLiteral
	if column > 0 {
		cxLine := ast.CXLineExpressionMake(prgrm, CurrentFile, line, prgrm.CXProgramSourceLineIntern(LineStr))
		if position, err := prgrm.CXLineGet(cxLine.Index); err == nil {
			position.LineColumn = column
		}
		element = append(element[:last:last], *cxLine, element[last])
	}
	return element
}

// SliceLiteralStructExpression handles a slice literal of the struct
// structName, `[]T{T{x: 1}, t}`, as SliceLiteralExpression does for []i32. A
// structPackage other than "" names the import of a struct of another package.
func SliceLiteralStructExpression(prgrm *ast.CXProgram, structPackage ast.CXNameText, structName ast.CXNameText, line int, column int, exprs []ast.CXExpression) []ast.CXExpression {
	if column == 0 {
		line = LineNo
	}
	elt := DeclarationSpecifiersStruct(prgrm, structName, structPackage, structPackage != "", CurrentFile, line, column)
	if elt.StructType == nil {
		return structLiteralInvalid(prgrm)
	}
	return sliceLiteralExpressionOf(prgrm, valuetypes.STRUCT, elt.StructType, nil, sliceLiteralStructElements(prgrm, elt.StructType, exprs, opcodetable.ElementPrefix))
}

// sliceLiteralStructElements gives each element of a literal of the struct strct
// its own variable named with prefix, as sliceLiteralStructElement does.
func sliceLiteralStructElements(prgrm *ast.CXProgram, strct *ast.CXStruct, exprs []ast.CXExpression, prefix ast.CXNameText) []ast.CXExpression {
	var elements []ast.CXExpression
	start := 0
	for i := range exprs {
		if exprs[i].Type == ast.CXOperationTypeLine || !exprs[i].TypeArrayLiteral() {
			continue
		}
		elements = append(elements, sliceLiteralStructElement(prgrm, strct, exprs[start:i+1], prefix)...)
		start = i + 1
	}
	return elements
}

// sliceLiteralStructElement assigns one element of a []strct literal to a new
// variable and ends with that variable, so it is appended like a literal.
func sliceLiteralStructElement(prgrm *ast.CXProgram, strct *ast.CXStruct, element []ast.CXExpression, prefix ast.CXNameText) []ast.CXExpression {
	if sliceLiteralStructInner(prgrm, element) {
		return element
	}
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	elementName := temporaryVariableNameGenerate(prgrm, prefix)
	elementArg := func(declaration bool) ast.CXTypeSignatureIndex {
		_, arg := ast.ArgumentMake(prgrm, elementName, CurrentFile, LineNo)
		sliceLiteralSetType(prgrm, arg, valuetypes.STRUCT, strct, nil, declaration)
		arg.Package = ast.CXPackageIndex(pkg.Index)
		arg.PreviouslyDeclared = true
		// A named signature lets the symbols table take the declaration as a temp.
		return ast.CXTypeSignatureOfCXArgDeprecateAlloc(prgrm, arg)
	}

	declCXLine := CXLineExpressionCurrentMake(prgrm)
	decl := ast.AtomicOperatorExpressionMake(prgrm, nil)
	prgrm.CXAtomicOps[decl.Index].Package = ast.CXPackageIndex(pkg.Index)
	prgrm.CXAtomicOps[decl.Index].OutputAdd(prgrm, elementArg(true))
	elementExpressions := []ast.CXExpression{*declCXLine, *decl}

	last := len(element) - 1
	for last > 0 && element[last].Type == ast.CXOperationTypeLine {
		last--
	}
	element[last].ExpressionType = ast.CXExpressionTypeUnused
	// The element written is at the element start, for the type error.
	elementAt := func() ast.CXTypeSignatureIndex {
		output := elementArg(false)
		if elementCXLine, _ := prgrm.PreviousCXLineGet(element, last); elementCXLine != nil && elementCXLine.LineNumber > 0 {
			if details := prgrm.CXTypeSignatureFromArrayGet(output).ArgDetails; details != ast.CXArgumentDebugGidNil {
				debug := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(details)
				debug.FileName, debug.FileLine, debug.FileColumn = elementCXLine.FileName, elementCXLine.LineNumber, elementCXLine.LineColumn
			}
		}
		return output
	}
	switch {
	case len(prgrm.CXAtomicOps[element[last].Index].OutputsGet(prgrm)) == 0 && prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[element[last].Index].Callee) == nil:
		// T{} leaves the declared variable zero.
	case prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[element[last].Index].Callee) == nil:
		// A elementOutputs: elementName = elementOutputs, which type checks it.
		elementOutputs := prgrm.CXAtomicOps[element[last].Index].OutputsGet(prgrm)
		elementExpressions = append(elementExpressions, element[:last]...)
		assign := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity))
		prgrm.CXAtomicOps[assign.Index].Package = ast.CXPackageIndex(pkg.Index)
		prgrm.CXAtomicOps[assign.Index].OutputAdd(prgrm, elementAt())
		prgrm.CXAtomicOps[assign.Index].InputAdd(prgrm, elementOutputs[0])
		elementExpressions = append(elementExpressions, *assign)
	default:
		// A call writes its result to elementName.
		prgrm.CXAtomicOps[element[last].Index].Outputs = nil
		prgrm.CXAtomicOps[element[last].Index].OutputAdd(prgrm, elementAt())
		elementExpressions = append(elementExpressions, element...)
	}

	use := ast.AtomicOperatorExpressionMake(prgrm, nil)
	prgrm.CXAtomicOps[use.Index].Package = ast.CXPackageIndex(pkg.Index)
	prgrm.CXAtomicOps[use.Index].OutputAdd(prgrm, elementArg(false))
	use.ExpressionType = ast.CXExpressionTypeArrayLiteral
	return append(elementExpressions, *use)
}

// PrimaryStructLiteral creates a struct literal value. Its fields are written
// to a new zeroed variable, which the last expression gives as the value. A
// missing struct is an error at line and column, where its name is, or at the
// token the parser is at for a column of 0.
func PrimaryStructLiteral(prgrm *ast.CXProgram, structName ast.CXNameText, line int, column int, structFields []ast.CXExpression) []ast.CXExpression {
	if len(prgrm.ImportScoped) > 0 {
		pkg, err := prgrm.CurrentPackageGet()
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}
		structNameGid := prgrm.CXProgramNameIntern(structName)
		if source := importScopedSource(prgrm, pkg, CurrentFile, structNameGid); source != nil {
			if _, found := source.Structs[structNameGid]; found {
				return PrimaryStructLiteralExternal(prgrm, prgrm.CXProgramNameText(source.NameGid), structName, line, column, structFields)
			}
		}
	}
	literalName := temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
	writes, strct := primaryStructLiteralWrites(prgrm, structName, line, column, literalName, structFields)
	if strct == nil {
		return structLiteralInvalid(prgrm)
	}
	return structLiteralValue(prgrm, strct, literalName, writes)
}

// PrimaryStructLiteralReference creates &T{...}, the address of the value
// PrimaryStructLiteral makes, which escape analysis may move to the heap.
func PrimaryStructLiteralReference(prgrm *ast.CXProgram, operator CXOperatorSymbolText, structName ast.CXNameText, structFields []ast.CXExpression) []ast.CXExpression {
	return UnaryExpression(prgrm, operator, PrimaryStructLiteral(prgrm, structName, LineNo, 0, structFields))
}

// primaryStructLiteralWrites makes each field write of a struct literal of
// structName write outputName.field, and returns the struct.
func primaryStructLiteralWrites(prgrm *ast.CXProgram, structName ast.CXNameText, line int, column int, outputName stringpool.StringGid, structFields []ast.CXExpression) ([]ast.CXExpression, *ast.CXStruct) {
	var writeExpressions []ast.CXExpression
	var structResult *ast.CXStruct
	var fieldNames []stringpool.StringGid
	structNameGid := prgrm.CXProgramNameIntern(structName)

	if pkg, err := prgrm.CurrentPackageGet(); err == nil {
		if strct, err := prgrm.StructGet(structNameGid, pkg.NameGid); err == nil {
			structResult = strct
			for _, expr := range structFields {
				if expr.Type == ast.CXOperationTypeLine {
					continue
				}
				// A method call or a nested value is not a field write.
				if expr.ExpressionType != ast.CXExpressionTypeStructLiteralField {
					writeExpressions = append(writeExpressions, expr)
					continue
				}
				structLiteralFieldRepeatedCheck(prgrm, &fieldNames, expr)
				// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
				// Now an arena getter, site S1009.
				cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
				if err != nil {
					CompileErrorStatementFailureAdd(prgrm, err)
					return nil, nil
				}

				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S1010.
				cxAtomicOpOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(cxAtomicOp.OutputsGet(prgrm)[0])
				if cxAtomicOpOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
					cxAtomicOpOutputIdx := cxAtomicOpOutputTypeSig.Meta
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1741.
					outputArgumentName := prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).NameGid
					structLiteralValueTypeSet(prgrm, strct, prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)), outputArgumentName)

					_, field := ast.ArgumentMake(prgrm, outputArgumentName, CurrentFile, LineNo)
					argumentDebugPositionCopy(prgrm, field.ArgDetails, cxAtomicOpOutputTypeSig.ArgDetails)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1742.
					field.Type = prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Type
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1743.
					field.PointerTargetType = prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).PointerTargetType
					field.StructType = strct

					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1744.
					prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Package = ast.CXPackageIndex(pkg.Index)

					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1745.
					if prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).StructType == nil {
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1746.
						prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).StructType = strct
					}

					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1747.
					prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Size = strct.StructSizeGet(prgrm)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1748.
					prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).NameGid = outputName
					cxAtomicOpOutputTypeSig.NameGid = outputName

					fieldIdx := ast.CXArgumentIndex(field.Index)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1749.
					prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Fields = append(prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Fields, fieldIdx)
				} else if cxAtomicOpOutputTypeSig.Type == ast.TypeAtomic {
					// TODO: give proper change when we implement type_structs
					// Looks like we have to convert the arg to type cx arg deprecate again
					argDetailsGid := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugAlloc()
					argDetails := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(argDetailsGid)
					argDetails.FileName = CurrentFile
					argDetails.FileLine = LineNo
					argDetails.FileColumn = prgrm.CXProgramCompileErrorColumn(argDetails.FileName, argDetails.FileLine)
					_, newCXArg := prgrm.CXArgumentAlloc()
					newCXArg.ArgDetails = argDetailsGid
					newCXArg.Type = valuetypes.Code(cxAtomicOpOutputTypeSig.Meta)
					newCXArg.Package = ast.CXPackageIndex(pkg.Index)
					newCXArg.Offset = cxAtomicOpOutputTypeSig.Offset

					newCXArg.StructType = strct
					newCXArg.Size = strct.StructSizeGet(prgrm)
					newCXArg.NameGid = outputName

					_, field := ast.ArgumentMake(prgrm, cxAtomicOpOutputTypeSig.NameGid, CurrentFile, LineNo)
					argumentDebugPositionCopy(prgrm, field.ArgDetails, cxAtomicOpOutputTypeSig.ArgDetails)
					field.Type = valuetypes.Code(cxAtomicOpOutputTypeSig.Meta)
					field.StructType = strct
					fieldIdx := ast.CXArgumentIndex(field.Index)

					newCXArg.Fields = append(newCXArg.Fields, fieldIdx)
					newCXArgIdx := ast.CXArgumentIndex(newCXArg.Index)

					cxAtomicOpOutputTypeSig.NameGid = outputName
					cxAtomicOpOutputTypeSig.Type = ast.TypeCXArgumentDeprecate
					cxAtomicOpOutputTypeSig.Meta = int(newCXArgIdx)
				} else if cxAtomicOpOutputTypeSig.Type == ast.TypePointerAtomic {
					// TODO: give proper change when we implement type_structs
					// Looks like we have to convert the arg to type cx arg deprecate again
					argDetailsGid := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugAlloc()
					argDetails := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(argDetailsGid)
					argDetails.FileName = CurrentFile
					argDetails.FileLine = LineNo
					argDetails.FileColumn = prgrm.CXProgramCompileErrorColumn(argDetails.FileName, argDetails.FileLine)
					_, newCXArg := prgrm.CXArgumentAlloc()
					newCXArg.ArgDetails = argDetailsGid
					newCXArg.Type = valuetypes.Code(cxAtomicOpOutputTypeSig.Meta)
					newCXArg.Package = ast.CXPackageIndex(pkg.Index)
					newCXArg.Offset = cxAtomicOpOutputTypeSig.Offset
					newCXArg.DeclarationSpecifiers = []int{opcodetable.DeclarationBasic, opcodetable.DerefPointer}

					newCXArg.StructType = strct
					newCXArg.Size = strct.StructSizeGet(prgrm)
					newCXArg.NameGid = outputName

					_, field := ast.ArgumentMake(prgrm, cxAtomicOpOutputTypeSig.NameGid, CurrentFile, LineNo)
					argumentDebugPositionCopy(prgrm, field.ArgDetails, cxAtomicOpOutputTypeSig.ArgDetails)
					field.Type = valuetypes.Code(cxAtomicOpOutputTypeSig.Meta)
					field.StructType = strct
					fieldIdx := ast.CXArgumentIndex(field.Index)

					newCXArg.Fields = append(newCXArg.Fields, fieldIdx)
					newCXArgIdx := ast.CXArgumentIndex(newCXArg.Index)

					cxAtomicOpOutputTypeSig.NameGid = outputName
					cxAtomicOpOutputTypeSig.Type = ast.TypeCXArgumentDeprecate
					cxAtomicOpOutputTypeSig.Meta = int(newCXArgIdx)
				} else {
					CompileErrorStatementAdd(prgrm, "type is not known")
					return nil, nil
				}

				expr.ExpressionType = ast.CXExpressionTypeStructLiteral
				writeExpressions = append(writeExpressions, expr)
			}
		} else {
			structLiteralMissing(prgrm, line, column, err)
		}
	} else {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil, nil
	}

	return writeExpressions, structResult
}

// PrimaryStructLiteralExternal creates a value of the struct literal
// importName.structName{...}, as PrimaryStructLiteral does.
func PrimaryStructLiteralExternal(prgrm *ast.CXProgram, importName ast.CXNameText, structName ast.CXNameText, line int, column int, structFields []ast.CXExpression) []ast.CXExpression {
	literalName := temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
	writes, strct := primaryStructLiteralExternalWrites(prgrm, importName, structName, line, column, literalName, structFields)
	if strct == nil {
		return structLiteralInvalid(prgrm)
	}
	return structLiteralValue(prgrm, strct, literalName, writes)
}

// primaryStructLiteralExternalWrites is primaryStructLiteralWrites for a
// struct of the package importName.
func primaryStructLiteralExternalWrites(prgrm *ast.CXProgram, importName ast.CXNameText, structName ast.CXNameText, line int, column int, outputName stringpool.StringGid, structFields []ast.CXExpression) ([]ast.CXExpression, *ast.CXStruct) {
	var writeExpressions []ast.CXExpression
	var structResult *ast.CXStruct
	var fieldNames []stringpool.StringGid
	structNameGid := prgrm.CXProgramNameIntern(structName)
	importNameGid := prgrm.CXProgramNameIntern(importName)
	if pkg, err := prgrm.CurrentPackageGet(); err == nil {
		if _, err := pkg.ImportGet(prgrm, importNameGid); err == nil {
			if strct, err := prgrm.StructGet(structNameGid, importNameGid); err == nil {
				structResult = strct
				for _, expr := range structFields {
					if expr.Type == ast.CXOperationTypeLine {
						continue
					}
					if expr.ExpressionType != ast.CXExpressionTypeStructLiteralField {
						writeExpressions = append(writeExpressions, expr)
						continue
					}
					structLiteralFieldRepeatedCheck(prgrm, &fieldNames, expr)
					// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
					// Now an arena getter, site S1023.
					cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
					if err != nil {
						CompileErrorStatementFailureAdd(prgrm, err)
						return nil, nil
					}

					// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
					// Now an arena getter, site S1024.
					cxAtomicOpOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(cxAtomicOp.OutputsGet(prgrm)[0])
					if cxAtomicOpOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
						cxAtomicOpOutputIdx := cxAtomicOpOutputTypeSig.Meta
						_, field := ast.ArgumentMake(prgrm, stringpool.StringGidNil, CurrentFile, LineNo)
						argumentDebugPositionCopy(prgrm, field.ArgDetails, cxAtomicOpOutputTypeSig.ArgDetails)
						field.TypeSet(valuetypes.IDENTIFIER)
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1750.
						field.NameGid = prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).NameGid
						structLiteralValueTypeSet(prgrm, strct, prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)), field.NameGid)

						expr.ExpressionType = ast.CXExpressionTypeStructLiteral

						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1751.
						prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Package = ast.CXPackageIndex(pkg.Index)
						// expr.ProgramOutput[0].Program = prgrm

						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1752.
						prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).StructType = strct
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1753.
						prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Size = strct.StructSizeGet(prgrm)
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1754.
						prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).NameGid = outputName
						cxAtomicOpOutputTypeSig.NameGid = outputName

						fieldIdx := ast.CXArgumentIndex(field.Index)
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S1755.
						prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Fields = append(prgrm.CXArgGet(ast.CXArgumentIndex(cxAtomicOpOutputIdx)).Fields, fieldIdx)
					} else if cxAtomicOpOutputTypeSig.Type == ast.TypeAtomic || cxAtomicOpOutputTypeSig.Type == ast.TypePointerAtomic {
						CompileErrorStatementAdd(prgrm, "type signature is type atomic")
						return nil, nil
					} else {
						CompileErrorStatementAdd(prgrm, "type is not known")
						return nil, nil
					}

					writeExpressions = append(writeExpressions, expr)
				}
			} else if !prgrm.CXProgramImportFailed(importNameGid) {
				// A package whose import failed has no types, and its import is the error.
				structLiteralMissing(prgrm, line, column, err)
			}
		} else {
			// A struct literal of a package the file does not import.
			structLiteralMissing(prgrm, line, column, err)
		}
	} else {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil, nil
	}

	return writeExpressions, structResult
}

// ArrayLiteralExpression creates an array literal expression.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//	 arraySizes - len(arraySizes) is the length of the array while contents of
//					 arraySizes define the size of each dimension.
//	 typeCode - type code of the array.
//	 line, column - where the literal starts, or a column of 0 for the token the
//					 parser is at, where its errors are.
//	 exprs - the array of expressions composing the array literal expression.
func ArrayLiteralExpression(prgrm *ast.CXProgram, arraySizes []valuetypes.Pointer, typeCode valuetypes.Code, line int, column int, exprs []ast.CXExpression) []ast.CXExpression {
	return arrayLiteralExpressionOf(prgrm, arraySizes, typeCode, nil, nil, line, column, exprs)
}

// ArrayLiteralStructExpression handles an array literal of the struct
// structName, `[2]T{T{x: 1}, t}`, as ArrayLiteralExpression does for [2]i32.
func ArrayLiteralStructExpression(prgrm *ast.CXProgram, arraySizes []valuetypes.Pointer, structName ast.CXNameText, line int, column int, exprs []ast.CXExpression) []ast.CXExpression {
	if column == 0 {
		line = LineNo
	}
	elt := DeclarationSpecifiersStruct(prgrm, structName, "", false, CurrentFile, line, column)
	if elt.StructType == nil {
		return structLiteralInvalid(prgrm)
	}
	return arrayLiteralExpressionOf(prgrm, arraySizes, valuetypes.STRUCT, elt.StructType, nil, line, column, sliceLiteralStructElements(prgrm, elt.StructType, exprs, opcodetable.ArrayElementPrefix))
}

// arrayLiteralExpressionOf is ArrayLiteralExpression for elements of type
// typeCode, or of the struct strct when it is set.
func arrayLiteralExpressionOf(prgrm *ast.CXProgram, arraySizes []valuetypes.Pointer, typeCode valuetypes.Code, strct *ast.CXStruct, template *ast.CXArgument, line int, column int, exprs []ast.CXExpression) []ast.CXExpression {
	var literalExpressions []ast.CXExpression

	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	symName := temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)

	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1027.
	arrVarExprCXLine := CXLineExpressionCurrentMake(prgrm)
	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1028.
	arrVarExpr := ast.AtomicOperatorExpressionMake(prgrm, nil)
	arrVarExprAtomicOpIdx := arrVarExpr.Index

	prgrm.CXAtomicOps[arrVarExprAtomicOpIdx].Package = ast.CXPackageIndex(pkg.Index)
	_, arrVar := ast.ArgumentMake(prgrm, symName, CurrentFile, LineNo)
	sliceLiteralSetType(prgrm, arrVar, typeCode, strct, template, true)
	arrVar = DeclarationSpecifiers(arrVar, arraySizes, opcodetable.DeclarationArray)
	arrVar.Package = ast.CXPackageIndex(pkg.Index)
	arrVar.PreviouslyDeclared = true

	typeSigIdx := ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, arrVar)
	prgrm.CXAtomicOps[arrVarExprAtomicOpIdx].OutputAdd(prgrm, typeSigIdx)

	literalExpressions = append(literalExpressions, *arrVarExprCXLine, *arrVarExpr)

	for i := range exprs {
		if exprs[i].Type != ast.CXOperationTypeLine && exprs[i].TypeArrayLiteral() {
			outputlessValueCheck(prgrm, exprs[:i+1])
		}
	}
	var endPointsCounter int
	for _, expr := range exprs {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
		// Now an arena getter, site S1031.
		expression, err := prgrm.CXAtomicOpGet(expr.Index)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}
		expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)

		if expr.TypeArrayLiteral() {
			expr.ExpressionType = ast.CXExpressionTypeUnused

			_, sym := ast.ArgumentMake(prgrm, symName, CurrentFile, LineNo)
			sliceLiteralSetType(prgrm, sym, typeCode, strct, template, false)
			sym.Package = ast.CXPackageIndex(pkg.Index)
			sym.PreviouslyDeclared = true

			idxArg := PrimaryWrite(prgrm, valuetypes.I32, valuetypes.LiteralBytes(int32(endPointsCounter)), false)
			// index is always i32
			// hence, always an atomic type

			_, indexTypeSignature := prgrm.CXTypeSignatureAlloc()
			indexTypeSignature.NameGid = idxArg.NameGid
			indexTypeSignature.Type = ast.TypeAtomic
			indexTypeSignature.Meta = int(idxArg.Type)
			indexTypeSignature.Offset = idxArg.Offset // important for this
			indexTypeSignature.Package = idxArg.Package
			indexTypeSignature.ArgDetails = idxArg.ArgDetails
			// The signature keeps the debug record of the dropped literal argument.
			prgrm.CXArgRelease(ast.CXArgumentIndex(idxArg.Index))

			indexTypeSignatureIdx := indexTypeSignature.Index
			endPointsCounter++

			sym.Indexes = append(sym.Indexes, indexTypeSignatureIdx)
			sym.DereferenceOperations = append(sym.DereferenceOperations, opcodetable.DerefArray)
			sym.Lengths = literalTemplateLengths(arraySizes, template)
			if template != nil {
				// tmp[i] has the element type, as the parser gives it.
				sym.DeclarationSpecifiers = append(sym.DeclarationSpecifiers, opcodetable.DeclarationIndexing)
				if expressionOperator == nil && len(expression.OutputsGet(prgrm)) > 0 {
					// &x stores the address, as tmp[i] = &x does.
					sym.PassBy = ast.CXTypeSignaturePassBy(prgrm, prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0]))
				}
			}

			// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
			// Now a constructor call, site S1036.
			symExprCXLine := CXLineExpressionCurrentMake(prgrm)
			// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
			// Now a constructor call, site S1037.
			symExpr := ast.AtomicOperatorExpressionMake(prgrm, nil)
			symExprAtomicOpIdx := symExpr.Index

			typeSigIdx := ast.CXTypeSignatureOfCXArgAlloc(prgrm, sym)
			prgrm.CXAtomicOps[symExprAtomicOpIdx].OutputAdd(prgrm, typeSigIdx)

			if expressionOperator == nil {
				// then it's a literal
				opIdx := prgrm.NativeFunctionInArrayAdd(ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity))
				prgrm.CXAtomicOps[symExprAtomicOpIdx].Callee = opIdx
				prgrm.CXAtomicOps[symExprAtomicOpIdx].Inputs = expression.Outputs
			} else {
				prgrm.CXAtomicOps[symExprAtomicOpIdx].Callee = expression.Callee
				prgrm.CXAtomicOps[symExprAtomicOpIdx].Inputs = expression.Inputs

				typeSigIdx := ast.CXTypeSignatureOfCXArgAlloc(prgrm, sym)
				// hack to get the correct lengths below
				// AtomicOperatorExpressionMake above may have grown CXAtomicOps, so refetch.
				// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
				// Now an arena getter, site S1041.
				expression, err = prgrm.CXAtomicOpGet(expr.Index)
				if err != nil {
					CompileErrorStatementFailureAdd(prgrm, err)
					return nil
				}
				expression.OutputAdd(prgrm, typeSigIdx)
			}
			prgrm.CXArgUnlessNamedRelease(sym, typeSigIdx)
			literalExpressions = append(literalExpressions, *symExprCXLine, *symExpr)
		} else {
			literalExpressions = append(literalExpressions, expr)
		}
	}

	if len(arraySizes) > 0 && valuetypes.Pointer(endPointsCounter) > arraySizes[0] {
		operands := ast.CompileErrorOperands{int64(arraySizes[0]), int64(endPointsCounter)}
		if column == 0 {
			prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeArrayLiteralLength, CurrentFile, LineNo, operands)
		} else {
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeArrayLiteralLength, CurrentFile, line, column, operands)
		}
	}

	symNameOutput := temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)

	_, symOutput := ast.ArgumentMake(prgrm, symNameOutput, CurrentFile, LineNo)
	sliceLiteralSetType(prgrm, symOutput, typeCode, strct, template, true)
	symOutput = DeclarationSpecifiers(symOutput, arraySizes, opcodetable.DeclarationArray)
	symOutput.Package = ast.CXPackageIndex(pkg.Index)
	symOutput.PreviouslyDeclared = true

	_, symInput := ast.ArgumentMake(prgrm, symName, CurrentFile, LineNo)
	sliceLiteralSetType(prgrm, symInput, typeCode, strct, template, false)
	symInput.Lengths = literalTemplateLengths(arraySizes, template)
	symInput.Package = ast.CXPackageIndex(pkg.Index)
	symInput.PreviouslyDeclared = true

	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1044.
	symExprCXLine := CXLineExpressionCurrentMake(prgrm)
	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1045.
	symExpr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity))
	symExprAtomicOpIdx := symExpr.Index
	prgrm.CXAtomicOps[symExprAtomicOpIdx].Package = ast.CXPackageIndex(pkg.Index)

	typeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, symOutput)
	prgrm.CXAtomicOps[symExprAtomicOpIdx].OutputAdd(prgrm, typeSigIdx)

	typeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, symInput)
	prgrm.CXAtomicOps[symExprAtomicOpIdx].InputAdd(prgrm, typeSigIdx)

	// symOutput.SynonymousTo = symInput.Name

	// marking the output so multidimensional arrays identify the expressions
	symExpr.ExpressionType = ast.CXExpressionTypeArrayLiteral
	literalExpressions = append(literalExpressions, *symExprCXLine, *symExpr)

	return literalExpressions
}

// StructLiteralFields creates an initial expression for the
// struct literal expression.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and arrays of the program.
//	structName - name of the struct.
func StructLiteralFields(prgrm *ast.CXProgram, structName ast.CXNameText, line int, column int) ast.CXExpression {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return ast.CXExpression{}
	}

	_, arg := ast.ArgumentMake(prgrm, stringpool.StringGidNil, CurrentFile, LineNo)
	// The errors of the field are at its name.
	details := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(arg.ArgDetails)
	details.FileLine, details.FileColumn = line, column
	arg.TypeSet(valuetypes.IDENTIFIER)
	arg.NameGid = prgrm.CXProgramNameIntern(structName)
	arg.Package = ast.CXPackageIndex(pkg.Index)

	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1049.
	expr := ast.AtomicOperatorExpressionMake(prgrm, nil)
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S1050.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return ast.CXExpression{}
	}

	typeSigIdx := ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, arg)
	expression.OutputAdd(prgrm, typeSigIdx)

	expression.Package = ast.CXPackageIndex(pkg.Index)
	return *expr
}

// structLiteralValueTypeSet types a struct literal field value that an
// operator such as -1 leaves untyped with the declared type of the field.
func structLiteralValueTypeSet(prgrm *ast.CXProgram, strct *ast.CXStruct, fieldArgument *ast.CXArgument, fieldName stringpool.StringGid) {
	if fieldArgument.Type != valuetypes.UNDEFINED {
		return
	}
	if fieldSig, err := strct.FieldGet(prgrm, fieldName); err == nil {
		if fieldSig.Type == ast.TypeCXArgumentDeprecate {
			fieldArgument.Type = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(fieldSig.Meta)).Type
		} else {
			fieldArgument.Type = fieldSig.TypeGet(prgrm)
		}
	}
}

// StructLiteralField writes value to the field fieldName of a struct literal,
// marked so PrimaryStructLiteral can tell the write from the value. The name
// is at line and column.
func StructLiteralField(prgrm *ast.CXProgram, fieldName ast.CXNameText, line int, column int, fieldExpressions []ast.CXExpression) []ast.CXExpression {
	fieldExpressions = ShortCircuitStrip(prgrm, fieldExpressions)
	outputlessValueCheck(prgrm, fieldExpressions)
	// OBJMODEL: state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346.
	// Now a slice of objects, sites S1482 S1483 S1484 S1485.
	field := []ast.CXExpression{StructLiteralFields(prgrm, fieldName, line, column)}
	var assignExpressions []ast.CXExpression
	if structLiteralReference(fieldExpressions) {
		assignExpressions = StructLiteralAssignment(prgrm, field, fieldExpressions)
	} else {
		assignExpressions = Assignment(prgrm, field, "=", fieldExpressions)
	}
	for i := len(assignExpressions) - 1; i >= 0; i-- {
		if assignExpressions[i].Type != ast.CXOperationTypeLine {
			assignExpressions[i].ExpressionType = ast.CXExpressionTypeStructLiteralField
			break
		}
	}
	return assignExpressions
}

// structLiteralReference reports whether value is &T{...}, the only struct
// literal that is not a value.
func structLiteralReference(fieldExpressions []ast.CXExpression) bool {
	for i := range fieldExpressions {
		if fieldExpressions[i].Type != ast.CXOperationTypeLine {
			return fieldExpressions[i].TypeStructLiteral()
		}
	}
	return false
}

// structLiteralVariable is a signature of the struct variable name, the
// declaration when declaration is set.
func structLiteralVariable(prgrm *ast.CXProgram, strct *ast.CXStruct, variableName stringpool.StringGid, declaration bool) ast.CXTypeSignatureIndex {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return 0
	}
	_, arg := ast.ArgumentMake(prgrm, variableName, CurrentFile, LineNo)
	sliceLiteralSetType(prgrm, arg, valuetypes.STRUCT, strct, nil, declaration)
	arg.Package = ast.CXPackageIndex(pkg.Index)
	arg.PreviouslyDeclared = true
	// A named signature lets the symbols table take the declaration as a temp.
	return ast.CXTypeSignatureOfCXArgDeprecateAlloc(prgrm, arg)
}

// structLiteralValue declares the variable name, which zeroes it, then runs
// writes and ends with an expression that gives the variable.
func structLiteralValue(prgrm *ast.CXProgram, strct *ast.CXStruct, variableName stringpool.StringGid, writes []ast.CXExpression) []ast.CXExpression {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	declCXLine := CXLineExpressionCurrentMake(prgrm)
	decl := ast.AtomicOperatorExpressionMake(prgrm, nil)
	prgrm.CXAtomicOps[decl.Index].Package = ast.CXPackageIndex(pkg.Index)
	prgrm.CXAtomicOps[decl.Index].OutputAdd(prgrm, structLiteralVariable(prgrm, strct, variableName, true))
	literalExpressions := []ast.CXExpression{*declCXLine, *decl}

	for i := range writes {
		if writes[i].Type != ast.CXOperationTypeLine && writes[i].TypeStructLiteral() {
			sig := prgrm.CXTypeSignatureFromArrayGet(prgrm.CXAtomicOps[writes[i].Index].OutputsGet(prgrm)[0])
			out := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(sig.Meta))
			if out.NameGid == variableName {
				out.DereferenceOperations = append(out.DereferenceOperations, opcodetable.DerefField)
			}
		}
		literalExpressions = append(literalExpressions, writes[i])
	}

	use := ast.AtomicOperatorExpressionMake(prgrm, nil)
	prgrm.CXAtomicOps[use.Index].Package = ast.CXPackageIndex(pkg.Index)
	prgrm.CXAtomicOps[use.Index].OutputAdd(prgrm, structLiteralVariable(prgrm, strct, variableName, false))
	return append(literalExpressions, *use)
}

// structLiteralFieldRepeatedCheck reports the field write expr when an
// earlier write of the same struct literal named its field.
func structLiteralFieldRepeatedCheck(prgrm *ast.CXProgram, fieldNames *[]stringpool.StringGid, expr ast.CXExpression) {
	fieldName := prgrm.CXTypeSignatureFromArrayGet(prgrm.CXAtomicOps[expr.Index].OutputsGet(prgrm)[0]).NameGid
	for _, seen := range *fieldNames {
		if seen == fieldName {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeStructLiteralFieldRepeated, prgrm.CXTypeSignatureFromArrayGet(prgrm.CXAtomicOps[expr.Index].OutputsGet(prgrm)[0]).ArgDetails, ast.CompileErrorOperands{int64(fieldName)})
			return
		}
	}
	*fieldNames = append(*fieldNames, fieldName)
}

// sliceLiteralStructInner reports whether element is a slice, such as a
// []T literal, an element of [][]T{...} that the outer [] gives its
// extra dimension. The append of the element checks its type.
func sliceLiteralStructInner(prgrm *ast.CXProgram, element []ast.CXExpression) bool {
	last := len(element) - 1
	for last > 0 && element[last].Type == ast.CXOperationTypeLine {
		last--
	}
	if last < 0 || len(prgrm.CXAtomicOps[element[last].Index].OutputsGet(prgrm)) == 0 {
		return false
	}
	sig := prgrm.CXTypeSignatureFromArrayGet(prgrm.CXAtomicOps[element[last].Index].OutputsGet(prgrm)[0])
	switch sig.Type {
	case ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		return true
	case ast.TypeCXArgumentDeprecate:
		return declarationSpecifierFound(prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(sig.Meta)), opcodetable.DeclarationSlice)
	}
	return false
}

// PrimaryStructLiteralExternalOf creates pkg.T{...}, where pkgExprs is the
// expression pkg, as PrimaryStructLiteralExternal does.
func PrimaryStructLiteralExternalOf(prgrm *ast.CXProgram, pkgExprs []ast.CXExpression, structName ast.CXNameText, line int, column int, structFields []ast.CXExpression) []ast.CXExpression {
	cxAtomicOp, err := prgrm.CXAtomicOpFromExpressionsGet(pkgExprs, 0)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	if len(cxAtomicOp.OutputsGet(prgrm)) == 0 {
		CompileErrorStatementAdd(prgrm, "a struct literal of a package that is not imported")
		return nil
	}
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S1492.
	importName := prgrm.CXTypeSignatureFromArrayGet(cxAtomicOp.OutputsGet(prgrm)[0]).NameGid
	return PrimaryStructLiteralExternal(prgrm, prgrm.CXProgramNameText(importName), structName, line, column, structFields)
}

// structLiteralInvalid is the value of a literal of a struct that does not
// exist, whose error is recorded. Its uses report nothing more.
func structLiteralInvalid(prgrm *ast.CXProgram) []ast.CXExpression {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	literalName := temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
	variable := func(declaration bool) ast.CXTypeSignatureIndex {
		_, arg := ast.ArgumentMake(prgrm, literalName, CurrentFile, LineNo)
		arg.TypeSet(valuetypes.INVALID)
		arg.Package = ast.CXPackageIndex(pkg.Index)
		arg.PreviouslyDeclared = !declaration
		return ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, arg)
	}
	declCXLine := CXLineExpressionCurrentMake(prgrm)
	decl := ast.AtomicOperatorExpressionMake(prgrm, nil)
	prgrm.CXAtomicOps[decl.Index].Package = ast.CXPackageIndex(pkg.Index)
	prgrm.CXAtomicOps[decl.Index].OutputAdd(prgrm, variable(true))
	use := ast.AtomicOperatorExpressionMake(prgrm, nil)
	prgrm.CXAtomicOps[use.Index].Package = ast.CXPackageIndex(pkg.Index)
	prgrm.CXAtomicOps[use.Index].OutputAdd(prgrm, variable(false))
	return []ast.CXExpression{*declCXLine, *decl, *use}
}

// structLiteralMissing records err, the struct of a literal that does not
// exist, at line and column, where its name is, or at the token the parser
// is at for a column of 0.
func structLiteralMissing(prgrm *ast.CXProgram, line int, column int, err error) {
	operands := ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, err.Error())}
	if column == 0 {
		prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeText, CurrentFile, LineNo, operands)
		return
	}
	prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeText, CurrentFile, line, column, operands)
}

// argumentDebugPositionCopy gives the debug record details the position of
// the debug record from.
func argumentDebugPositionCopy(prgrm *ast.CXProgram, details ast.CXArgumentDebugGid, from ast.CXArgumentDebugGid) {
	if details == ast.CXArgumentDebugGidNil || from == ast.CXArgumentDebugGidNil {
		return
	}
	file, line, column := ast.CXArgumentDebugPosition(prgrm, from)
	record := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(details)
	record.FileName, record.FileLine, record.FileColumn = file, line, column
}
