package astbuild

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"

	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// FunctionHeader takes a function name ('fnName') and either creates the
// function if it's not known before or returns the already existing function
// if it is.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		fnName - name of the function.
//	 receiver - the receiver of the method if the function is a method.
//				   i.e. func (sampleArg i32) SomeMethod(), sampleArg is the receiver.
//	 isMethod - If the function is a method (isMethod = true), then it adds the object that
//				   it's called on as the first argument.
//	 nameLine, nameColumn - the position of the name, which tells a second
//				   declaration of the name from the first, 0 when unknown.
func FunctionHeader(prgrm *ast.CXProgram, fnName ast.CXNameText, receiver []*ast.CXArgument, method bool, nameLine int, nameColumn int) ast.CXFunctionGid {
	if method {
		receiver = MethodReceiver(prgrm, receiver)
		if pkg, err := prgrm.CurrentPackageGet(); err == nil {
			receiverName := MethodReceiverName(prgrm, receiver[0], CurrentFile, nameLine, nameColumn)
			methodName := prgrm.CXProgramNameIntern(fnName)

			if fnIdx, ok := pkg.Methods[ast.CXPackageMethodKey{CXPackageMethodKeyStruct: receiverName, CXPackageMethodKeyMethod: methodName}]; ok {
				fnIdx = prgrm.FunctionDeclarationAt(fnIdx, CurrentFile, nameLine, nameColumn)
				fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)
				fn.InputAdd(prgrm, receiver[0])
				pkg.CurrentFunction = fnIdx
				return fnIdx
			} else {
				_, fn := ast.FunctionMake(prgrm, prgrm.CXProgramMethodNameIntern(receiverName, methodName), CurrentFile, LineNo)
				fn.InputAdd(prgrm, receiver[0])
				fnIdx := pkg.MethodAdd(prgrm, fn, receiverName, methodName)
				pkg.CurrentFunction = fnIdx

				return fnIdx
			}
		} else {
			CompileErrorStatementFailureAdd(prgrm, err)
			return ast.CXFunctionGidNil
		}
	} else {
		if pkg, err := prgrm.CurrentPackageGet(); err == nil {
			fnNameGid := prgrm.CXProgramNameIntern(fnName)
			if fn, err := prgrm.FunctionGet(fnNameGid, pkg.NameGid); err == nil {
				fnIdx := prgrm.FunctionDeclarationAt(prgrm.CXProgramFunctionGid(fn), CurrentFile, nameLine, nameColumn)
				pkg.CurrentFunction = fnIdx
				return fnIdx
			} else {
				_, fn := ast.FunctionMake(prgrm, fnNameGid, CurrentFile, LineNo)
				fnIdx := pkg.FunctionAdd(prgrm, fn)
				pkg.CurrentFunction = fnIdx

				return fnIdx
			}
		} else {
			CompileErrorStatementFailureAdd(prgrm, err)
			return ast.CXFunctionGidNil
		}
	}
}

// MethodReceiver records a method with more than one receiver at the second
// and returns the first.
func MethodReceiver(prgrm *ast.CXProgram, receiver []*ast.CXArgument) []*ast.CXArgument {
	if len(receiver) <= 1 {
		return receiver
	}
	prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeMethodReceiversMultiple, receiver[1].ArgDetails, ast.CompileErrorOperands{})
	for _, extra := range receiver[1:] {
		prgrm.CXArgBuilderRelease(extra)
	}
	return receiver[:1]
}

// MethodReceiverName is the struct name a method of receiver is declared
// under. A receiver that is no struct gets a name of the method's position
// that no identifier can spell, so its body still compiles and collides with
// nothing. A type that is not a struct is an error, a missing one has its own.
func MethodReceiverName(prgrm *ast.CXProgram, receiver *ast.CXArgument, file ast.SourceFileGid, line int, column int) stringpool.StringGid {
	if receiver.StructType != nil {
		return receiver.StructType.NameGid
	}
	if receiver.Type != valuetypes.INVALID {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeMethodReceiverType, receiver.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, ast.ArgumentFormattedType(prgrm, receiver))})
	}
	return prgrm.CxIrState.StringPool.StringPoolIntern(fmt.Appendf(nil, "*receiver%d:%d:%d", file, line, column))
}

// literalElementTypeCode is the error code of a literal element of the wrong
// type, written to the element variable name.
func literalElementTypeCode(prgrm *ast.CXProgram, elementName stringpool.StringGid) ast.CompileErrorCode {
	if bytes.HasPrefix(prgrm.CXProgramNameBytes(elementName), []byte(opcodetable.ArrayElementPrefix)) {
		return ast.CompileErrorCodeArrayLiteralElementType
	}
	return ast.CompileErrorCodeSliceLiteralElementType
}

// assignValueTypeError is the error of a value of type inputType written to
// target of type outputType. The unnamed result of func f() T is a return.
func assignValueTypeError(prgrm *ast.CXProgram, inputType valuetypes.CXTypeName, target stringpool.StringGid, outputType valuetypes.CXTypeName) (ast.CompileErrorCode, ast.CompileErrorOperands) {
	if bytes.HasPrefix(prgrm.CXProgramNameBytes(target), []byte(opcodetable.ResultName)) {
		return ast.CompileErrorCodeReturnValueType, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, inputType), ast.CompileErrorOperandIntern(prgrm, outputType)}
	}
	return ast.CompileErrorCodeAssignValueType, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, inputType), int64(target), ast.CompileErrorOperandIntern(prgrm, outputType)}
}

// FunctionResultUnnamed makes the result list of func f() T. The result
// gets a name no identifier can spell, so the body cannot refer to it.
func FunctionResultUnnamed(prgrm *ast.CXProgram, resultArgument *ast.CXArgument) []*ast.CXArgument {
	return FunctionResultsUnnamed(prgrm, []*ast.CXArgument{resultArgument})
}

// FunctionResultsUnnamed names the results of func f() (T, U) as
// FunctionResultUnnamed does, the first *result and the next *result1 on.
func FunctionResultsUnnamed(prgrm *ast.CXProgram, results []*ast.CXArgument) []*ast.CXArgument {
	pkg, err := prgrm.CurrentPackageGet()
	for i, resultArgument := range results {
		if err == nil {
			resultArgument.Package = ast.CXPackageIndex(pkg.Index)
		}
		resultName := ast.CXNameText(opcodetable.ResultName)
		if i > 0 {
			resultName += ast.CXNameText(strconv.Itoa(i))
		}
		resultArgument.NameGid = prgrm.CXProgramNameIntern(resultName)
	}
	return results
}

// FunctionAddParameters adds the function's input and output parameters.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		fnIdx - the index of the function in the main CXFunction array.
//	 inputs - parameters to be added in the function as input.
//	 outputs - parameters to be added in the function as output.
func FunctionAddParameters(prgrm *ast.CXProgram, fnIdx ast.CXFunctionGid, inputs, outputs []*ast.CXArgument) {
	fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)

	fnInputs := fn.InputsGet(prgrm)
	if len(fnInputs) != len(inputs) {
		// it must be a method declaration
		// so we save the first input
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureRelease(gid), phase 4 #331.
		// Now a dropped object, site S0726.
		fn.Inputs.Fields = fn.Inputs.Fields[:1]
	} else {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureRelease(gid), phase 4 #331.
		// Now a dropped object, site S0727.
		fn.Inputs.Fields = nil
	}

	// we need to wipe the inputs recognized in the first pass
	// as these don't have all the fields correctly
	fn.Outputs = nil

	for _, inp := range inputs {
		fn.LocalVariableNameAdd(inp.NameGid)
		fn.InputAdd(prgrm, inp)
	}

	for _, out := range outputs {
		fn.LocalVariableNameAdd(out.NameGid)
		fn.OutputAdd(prgrm, out)
	}
}

func parseOperator(prgrm *ast.CXProgram, expr *ast.CXExpression) bool {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0728.
	exprAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return false
	}
	exprAtomicOpOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(exprAtomicOp.Callee)
	if exprAtomicOpOperator != nil && exprAtomicOpOperator.Opcode > opcodetable.StartParseOps && exprAtomicOpOperator.Opcode < opcodetable.EndParseOps {
		return true
	}
	return false
}

// UndValidTypesCheck checks if an expression with a generic operator (operators that
// accept `cxcore.TYPE_UNDEFINED` arguments) is receiving arguments of valid types. For example,
// the expression `sa + sb` is not valid if they are struct instances.
func UndValidTypesCheck(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) {
	expressionIdx := exprs[currIndex].Index
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[expressionIdx].Callee)
	if expressionOperator != nil && ast.OpcodeOperator(expressionOperator.Opcode) && !ArgsAllBasicTypes(prgrm, &exprs[currIndex]) {
		file, line := expressionLine(prgrm, exprs, currIndex)
		prgrm.CXProgramCompileErrorAddLine(ast.CompileErrorCodeOperatorArgumentTypes, file, line, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, opcodetable.OpcodeNameOf(expressionOperator.Opcode))})
	}
}

// FunctionParametersDeclare processes the scoping, offsets, and final size
// of the parameter args of the function.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		symbols - a slice of string-CXArg map which corresponds to
//				  the scoping of the  CXArguments. Each element in the slice
//				  corresponds to a different scope. The innermost scope is
//				  the last element of the slice.
//	 offset - offset to use by statements (excluding inputs, outputs
//				 and receiver).
//	 fnIdx - the index of the function in the main CXFunction array.
//	 params - function parameters to be processed.
func FunctionParametersDeclare(prgrm *ast.CXProgram, symbolTable *SymbolTable, offset *valuetypes.Pointer, fnIdx ast.CXFunctionGid, params []ast.CXTypeSignatureIndex) {
	fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)

	for _, paramIdx := range params {
		SymbolsTableUpdate(prgrm, symbolTable, paramIdx, offset, false)
		// We remove it from local var array since it is already added to the symbols
		// if fn.LocalVariableDeclared(typeSignatureName) {
		// 	err := fn.LocalVariableFromArrayRemove(typeSignatureName)
		// 	if err != nil {
		// 		panic(err)
		// 	}
		// }

		GiveOffset(prgrm, symbolTable, paramIdx)
		PointerAdd(prgrm, fn, paramIdx)

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0732.
		typeSig := prgrm.CXTypeSignatureFromArrayGet(paramIdx)
		var param *ast.CXArgument
		if typeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0733.
			param = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta))
		} else {
			continue
		}

		// as these are declarations, they should not have any dereference operations
		param.DereferenceOperations = nil
	}
}

// FunctionDeclaration completes the function's composition.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		fnIdx - the index of the function in the main CXFunction array.
//	 inputs - parameters to be added in the function as input.
//	 outputs - parameters to be added in the function as output.
//	 exprs - expression statements inside the function.
func FunctionDeclaration(prgrm *ast.CXProgram, fnIdx ast.CXFunctionGid, inputs, outputs []*ast.CXArgument, exprs []ast.CXExpression) {
	// getting offset to use by statements (excluding inputs, outputs and receiver).
	var offset valuetypes.Pointer

	symIndex := make([]map[SymbolTableKey]int, 0)
	symIndex = append(symIndex, make(map[SymbolTableKey]int))

	symbolTable := &SymbolTable{
		varCount: 1,

		// symbols is a slice of string-int map which corresponds to
		// the scoping of the local variables. Each element in the slice
		// corresponds to a different scope. The innermost scope is
		// the last element of the slice.
		symbolsIndex: symIndex,
		symbols:      make([]ast.CXTypeSignatureIndex, 0),
	}

	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	pkg.CurrentFunction = fnIdx
	fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)

	scopeGlobalsCheckBegin(fnIdx)
	symbolTable.escaped, exprs = escapeFunction(prgrm, fn, inputs, outputs, exprs)
	FunctionAddParameters(prgrm, fnIdx, inputs, outputs)
	ShortCircuitJumpsResolve(prgrm, exprs)
	GoTosResolve(prgrm, exprs)
	LoopJumpsOutsideLoopReport(prgrm, exprs)
	FunctionExpressionsAdd(prgrm, fnIdx, exprs)
	fn = prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)
	FunctionParametersDeclare(prgrm, symbolTable, &offset, fnIdx, fn.InputsGet(prgrm))
	FunctionParametersDeclare(prgrm, symbolTable, &offset, fnIdx, fn.OutputsGet(prgrm))

	for i, expr := range fn.Expressions {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
		// Now an arena getter, site S0736.
		exprAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}

		for s := uint8(0); s < expr.ExpressionScopeOpenCount; s++ {
			symbolTable.symbolsIndex = append(symbolTable.symbolsIndex, make(map[SymbolTableKey]int))
		}

		if !MethodCallResolve(prgrm, &expr, symbolTable) {
			// Only the results are declared, as types.INVALID placeholders.
			ExpressionArgumentsResolve(prgrm, symbolTable, &offset, fnIdx, exprAtomicOp.OutputsGet(prgrm), &expr, false)
			symbolsScopeClose(symbolTable, expr)
			continue
		}

		incDec := incDecOperandMissing(prgrm, exprAtomicOp)
		ExpressionArgumentsResolve(prgrm, symbolTable, &offset, fnIdx, exprAtomicOp.InputsGet(prgrm), &expr, true)
		if incDec {
			incDecOperandAdd(prgrm, exprAtomicOp)
		}
		ExpressionArgumentsResolve(prgrm, symbolTable, &offset, fnIdx, exprAtomicOp.OutputsGet(prgrm), &expr, false)
		checkOperatorSameType(prgrm, fn.Expressions, i)

		PointerStructsResolve(prgrm, &expr)
		TemporaryVariableComplete(prgrm, &expr)
		SliceAssignmentComplete(prgrm, &expr)
		StringAssignmentPassBySet(prgrm, &expr)
		// ProcessReferenceAssignment(prgrm, &expr)
		ShortDeclarationComplete(prgrm, &expr, fn.Expressions, i, &offset)
		testExpressionResolve(prgrm, fn.Expressions, i)
		if expressionOperandInvalid(prgrm, exprAtomicOp) {
			// A placeholder of a reported error, so its type checks would only repeat it.
			symbolsScopeClose(symbolTable, expr)
			continue
		}

		functionReferenceInputsResolve(prgrm, exprAtomicOp)
		if !TypesCheck(prgrm, fn.Expressions, i) {
			symbolsScopeClose(symbolTable, expr)
			continue
		}
		UndValidTypesCheck(prgrm, fn.Expressions, i)
		checkOperatorOperands(prgrm, fn.Expressions, i)
		checkOperatorResultType(prgrm, fn.Expressions, i)
		checkSliceBuiltinTypes(prgrm, fn.Expressions, i)
		TypedOperatorResolve(prgrm, fn.Expressions, i)
		functionValueInputsResolve(prgrm, exprAtomicOp)
		symbolsScopeClose(symbolTable, expr)
	}

	fn = prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)
	for _, slot := range symbolTable.escapedSlots {
		gcRootAddEscapeSlot(fn, slot.escapeSlotOffset)
	}
	fn.ExpressionCount = len(fn.Expressions)
	fn.FrameSizeBytes = offset

	releaseFunctionSymbols(prgrm, symbolTable)
	scopeGlobalsEnd(prgrm)
}

// symbolsScopeClose closes the scopes that expr ends.
func symbolsScopeClose(symbolTable *SymbolTable, expr ast.CXExpression) {
	closeCount := int(expr.ExpressionScopeCloseCount)
	if closeCount >= len(symbolTable.symbolsIndex) {
		// The function scope stays open.
		CompileErrorStatementAdd(AST, "a block closes that is not open")
		closeCount = max(len(symbolTable.symbolsIndex)-1, 0)
	}
	symbolTable.symbolsIndex = symbolTable.symbolsIndex[:len(symbolTable.symbolsIndex)-closeCount]
}

// TypedOperatorResolve gets the proper typed operator for the expression.
// i.e. add -> i32.add
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and arrays of the program.
//	exprs, currIndex - the expressions and the index of the one to process.
func TypedOperatorResolve(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) {
	expr := &exprs[currIndex]
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0737.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	if expressionOperator == nil {
		return
	}
	if ast.OpcodeOperator(expressionOperator.Opcode) {
		atomicType := operatorOperandType(prgrm, expression.InputsGet(prgrm)[0])

		typedOp := opcodetable.OpcodeOperatorOf(atomicType, expressionOperator.Opcode)
		if typedOp == 0 {
			if !opcodetable.OpcodeHandled(expressionOperator.Opcode) {
				file, line := expressionLine(prgrm, exprs, currIndex)
				prgrm.CXProgramCompileErrorAddLine(ast.CompileErrorCodeOperatorArgumentTypes, file, line, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, opcodetable.OpcodeNameOf(expressionOperator.Opcode))})
			}
			return
		}

		expressionOperator.Opcode = typedOp

	}
}

// operatorOperandType returns the type an operator dispatches on for one
// operand. A pointer that is not dereferenced dispatches as types.POINTER.
func operatorOperandType(prgrm *ast.CXProgram, sigIdx ast.CXTypeSignatureIndex) valuetypes.Code {
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0739.
	sig := prgrm.CXTypeSignatureFromArrayGet(sigIdx)
	if sig.Type != ast.TypeCXArgumentDeprecate {
		if sig.Type == ast.TypePointerAtomic {
			return valuetypes.POINTER
		}
		return sig.TypeGet(prgrm)
	}

	// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
	// Now an arena getter, site S0740.
	arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(sig.Meta))
	if declaredAsPointer(arg.AssignmentElementGet(prgrm).DeclarationSpecifiers) {
		return valuetypes.POINTER
	}
	return arg.TypeGet(prgrm)
}

// declaredAsPointer reports whether the outermost declaration specifier left
// after dereferences and indexing is a pointer.
func declaredAsPointer(specs []int) bool {
	var stack []int
	for _, spec := range specs {
		switch spec {
		case opcodetable.DeclarationDeref, opcodetable.DeclarationIndexing:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
			stack = append(stack, spec)
		}
	}
	return len(stack) > 0 && stack[len(stack)-1] == opcodetable.DeclarationPointer
}

// pointerIndexedBeforeDeref reports whether specs index a pointer before the
// first dereference, as in p[i] or *p[i] on a *[]T.
func pointerIndexedBeforeDeref(specs []int) bool {
	for _, spec := range specs {
		switch spec {
		case opcodetable.DeclarationDeref:
			return false
		case opcodetable.DeclarationIndexing:
			return true
		}
	}
	return false
}

var operatorSymbols = map[int]CXOperatorSymbolText{
	opcodetable.OpEqual:    "==",
	opcodetable.OpUnequal:  "!=",
	opcodetable.OpLt:       "<",
	opcodetable.OpGt:       ">",
	opcodetable.OpLteq:     "<=",
	opcodetable.OpGteq:     ">=",
	opcodetable.OpBitand:   "&",
	opcodetable.OpBitor:    "|",
	opcodetable.OpBitxor:   "^",
	opcodetable.OpBitclear: "&^",
	opcodetable.OpBitshl:   "<<",
	opcodetable.OpBitshr:   ">>",
	opcodetable.OpMul:      "*",
	opcodetable.OpDiv:      "/",
	opcodetable.OpMod:      "%",
	opcodetable.OpAdd:      "+",
	opcodetable.OpSub:      "-",
	opcodetable.OpNeg:      "-",
}

// checkOperatorOperands rejects the operators that language revision 1
// removed: every operator on str, and ordering on pointers.
func checkOperatorOperands(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) {
	expression, err := prgrm.CXAtomicOpFromExpressionsGet(exprs, currIndex)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	if expressionOperator == nil || !ast.OpcodeOperator(expressionOperator.Opcode) || len(expression.InputsGet(prgrm)) == 0 {
		return
	}

	opCode := expressionOperator.Opcode
	sym := operatorSymbols[opCode]
	code := ast.CompileErrorCodeNil
	switch operatorOperandType(prgrm, expression.InputsGet(prgrm)[0]) {
	case valuetypes.STR:
		switch opCode {
		case opcodetable.OpEqual, opcodetable.OpUnequal:
			code = ast.CompileErrorCodeStrEqualityOperator
		case opcodetable.OpLt, opcodetable.OpGt, opcodetable.OpLteq, opcodetable.OpGteq:
			code = ast.CompileErrorCodeStrOrderingOperator
		case opcodetable.OpAdd:
			code = ast.CompileErrorCodeStrConcatenation
		default:
			code = ast.CompileErrorCodeStrArithmeticOperator
		}
	case valuetypes.POINTER:
		switch opCode {
		case opcodetable.OpLt, opcodetable.OpGt, opcodetable.OpLteq, opcodetable.OpGteq:
			code = ast.CompileErrorCodePointerOrderingOperator
		}
	}
	if code == ast.CompileErrorCodeNil {
		return
	}

	file, line := expressionLine(prgrm, exprs, currIndex)
	column := prgrm.CXProgramCompileErrorColumn(file, line)
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0742.
	if sig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0]); sig.ArgDetails != ast.CXArgumentDebugGidNil {
		if sigFile, sigLine, sigColumn := ast.CXArgumentDebugPosition(prgrm, sig.ArgDetails); sigLine > 0 {
			file, line, column = sigFile, sigLine, sigColumn
		}
	}
	prgrm.CXProgramCompileErrorAddPosition(code, file, line, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, sym)})
}

// checkOperatorResultType rejects an arithmetic or bitwise result stored in
// a variable of another type, as in var f f32 = -1 (no implicit casting).
func checkOperatorResultType(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) {
	expression, err := prgrm.CXAtomicOpFromExpressionsGet(exprs, currIndex)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	if expressionOperator == nil || !ast.OpcodeOperator(expressionOperator.Opcode) || ast.OpcodeOperatorComparison(expressionOperator.Opcode) {
		return
	}
	inputs := expression.InputsGet(prgrm)
	outputs := expression.OutputsGet(prgrm)
	if len(inputs) == 0 || len(outputs) != 1 {
		return
	}
	outputTypeSig := prgrm.CXTypeSignatureFromArrayGet(outputs[0])
	if TemporaryVariable(prgrm, outputTypeSig.NameGid) || typeSignatureUndefined(prgrm, outputTypeSig) {
		return
	}
	inputTypeSig := prgrm.CXTypeSignatureFromArrayGet(inputs[0])
	if typeSignatureUndefined(prgrm, inputTypeSig) || opcodetable.OpcodeOperatorOf(operatorOperandType(prgrm, inputs[0]), expressionOperator.Opcode) == 0 {
		return
	}
	inputType := ast.FormattedTypeGet(prgrm, inputTypeSig)
	outputType := ast.FormattedTypeGet(prgrm, outputTypeSig)
	if inputType == outputType {
		return
	}
	outputName := outputTypeSig.NameGid
	if outputTypeSig.Type == ast.TypeCXArgumentDeprecate {
		outputName = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outputTypeSig.Meta)).AssignmentElementGet(prgrm).NameGid
	}
	file, line := expressionLine(prgrm, exprs, currIndex)
	column := prgrm.CXProgramCompileErrorColumn(file, line)
	if sigFile, sigLine, sigColumn := ast.CXArgumentDebugPosition(prgrm, outputTypeSig.ArgDetails); sigLine > 0 {
		file, line, column = sigFile, sigLine, sigColumn
	} else if sigFile, sigLine, sigColumn := ast.CXArgumentDebugPosition(prgrm, inputTypeSig.ArgDetails); sigLine > 0 {
		file, line, column = sigFile, sigLine, sigColumn
	}
	code, operands := assignValueTypeError(prgrm, inputType, StripNameNumber(prgrm, outputName), outputType)
	prgrm.CXProgramCompileErrorAddPosition(code, file, line, column, operands)
}

// FunctionCall completes the array of expressions for postfix function call.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		exprs - the array of expressions.
//	 arguments - the expressions of each input argument of the function.
func FunctionCall(prgrm *ast.CXProgram, exprs []ast.CXExpression, arguments [][]ast.CXExpression) []ast.CXExpression {
	if len(exprs) == 0 {
		CompileErrorStatementAdd(prgrm, "call of an expression without a value")
		return nil
	}
	expr := exprs[len(exprs)-1]

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0743.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	if expressionOperator == nil {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0745.
		expressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0])
		// A possible method call has fields, an atomic output has none.
		fieldless := true
		if expressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0747.
			fieldless = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionOutputTypeSig.Meta)).Fields == nil
		}

		opName := expressionOutputTypeSig.NameGid
		opPkgIdx := expressionOutputTypeSig.Package

		// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
		// Now an arena getter, site S0749.
		opPkg, err := prgrm.PackageFromArrayGet(opPkgIdx)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}

		if op, err := prgrm.FunctionGet(opName, opPkg.NameGid); err == nil && fieldless {
			expression.Callee = prgrm.CXProgramFunctionGid(op)
		} else if fieldless && functionValueNamed(prgrm, opPkg, opName) {
			// f(x) for a variable f, which functionValueCallResolve checks
			// holds a function value once its type is known (skycoin-cx#895).
			// It takes the method call form, with f as the first input.
			exprs[len(exprs)-1].ExpressionType = ast.CXExpressionTypeMethodCall
			functionIdx := expression.OutputsGet(prgrm)[0]
			arguments := expression.InputsGet(prgrm)
			expression.Outputs = nil
			expression.Inputs = nil
			expression.InputAdd(prgrm, functionIdx)
			for _, argumentIdx := range arguments {
				expression.InputAdd(prgrm, argumentIdx)
			}
		} else if fieldless {
			// then it's not a possible method call
			prgrm.CXProgramCompileErrorAdd(ast.CompileErrorCodeText, CurrentFile, LineNo, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, err.Error())})
			expression.Callee = invalidFunctionIndex(prgrm, opPkgIdx, opName)
		} else {
			// The receiver names the method as its last field and is the first input.
			exprs[len(exprs)-1].ExpressionType = ast.CXExpressionTypeMethodCall
			receiverIdx := expression.OutputsGet(prgrm)[0]
			arguments := expression.InputsGet(prgrm)
			expression.Outputs = nil
			expression.Inputs = nil
			expression.InputAdd(prgrm, receiverIdx)
			for _, argumentIdx := range arguments {
				expression.InputAdd(prgrm, argumentIdx)
			}
		}

		if len(expression.OutputsGet(prgrm)) > 0 && fieldless {
			expression.Outputs = nil
		}
	}
	if !exprs[len(exprs)-1].TypeMethodCall() {
		exprs[len(exprs)-1].ExpressionType = ast.CXExpressionTypeFunctionCall
	}

	args, argumentLast := functionCallArguments(arguments)
	var nestedExprs []ast.CXExpression
	for i, inpExpr := range args {
		if inpExpr.Type == ast.CXOperationTypeLine {
			continue
		}
		if inpExpr.TypeArrayLiteral() {
			// A literal in an argument belongs to this call, not to a literal around it.
			inpExpr.ExpressionType = ast.CXExpressionTypeUnused
		}

		// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
		// Now an arena getter, site S0750.
		inpExprAtomicOp, err := prgrm.CXAtomicOpGet(inpExpr.Index)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}
		inpExprAtomicOpOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(inpExprAtomicOp.Callee)

		inpExprCXLine, err := prgrm.PreviousCXLineGet(args, i)
		if err != nil {
			// An argument such as -1 has no line of its own.
			inpExprCXLine = &ast.CXLine{LineSourceIndex: LineNo}
		}
		if inpExprAtomicOpOperator == nil && !argumentLast[i] && !inpExpr.TypeMethodCall() {
			// A declaration inside an argument, such as the variable of a literal.
			nestedExprs = append(nestedExprs, inpExpr)
			continue
		}

		if inpExprAtomicOpOperator != nil && inpExprAtomicOpOperator.Opcode == opcodetable.OpJmp {
			// A short-circuit jmp of && or || inside an argument.
			nestedExprs = append(nestedExprs, inpExpr)
			continue
		}
		if inpExprAtomicOpOperator == nil && !inpExpr.TypeMethodCall() {
			typeSigIdx := inpExprAtomicOp.OutputsGet(prgrm)[0]

			// typeSig := prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)

			// // TODO: This is still to be improved
			// // Get its CX argument if its type cx arg deprecate
			// var typeSigArg *ast.CXArgument = &ast.CXArgument{}
			// if typeSig.Type == ast.TypeCXArgumentDeprecate {
			// 	typeSigArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta))

			// 	// If an atomic type, convert cx type signature to type atomic/
			// 	if ast.CXArgumentTypeAtomic(typeSigArg) {
			// 		typeSig.Name = typeSigArg.Name
			// 		typeSig.Type = ast.TypeAtomic
			// 		typeSig.Meta = int(typeSigArg.Type)
			// 		typeSig.Offset = typeSigArg.Offset
			// 		typeSig.Package = typeSigArg.Package
			// 	}
			// } else if typeSig.Type == ast.TypeAtomic || typeSig.Type == ast.TypePointerAtomic {
			// 	// do nothing
			// }

			// then it's a literal
			expression.InputAdd(prgrm, typeSigIdx)
		} else {
			// then it's a function call
			outputGiven := len(inpExprAtomicOp.OutputsGet(prgrm)) > 0
			if !outputGiven && len(inpExprAtomicOpOperator.OutputsGet(prgrm)) == 0 {
				inpExprAtomicOpOperator = outputlessCallInvalidate(prgrm, inpExprAtomicOp, inpExprAtomicOpOperator, CurrentFile, inpExprCXLine.LineSourceIndex)
			}
			if len(inpExprAtomicOp.OutputsGet(prgrm)) < 1 {
				var out *ast.CXArgument

				inpExprAtomicOpOperatorOutputs := inpExprAtomicOpOperator.OutputsGet(prgrm)
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0753.
				inpExprAtomicOpOperatorOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(inpExprAtomicOpOperatorOutputs[0])
				var inpExprAtomicOpOperatorOutputArg *ast.CXArgument
				if inpExprAtomicOpOperatorOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S0755.
					inpExprAtomicOpOperatorOutputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inpExprAtomicOpOperatorOutputTypeSig.Meta))

					var typeSigIdx ast.CXTypeSignatureIndex

					// if undefined type, then adopt argument's type
					if inpExprAtomicOpOperatorOutputArg.Type == valuetypes.UNDEFINED {
						// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
						// Now an arena getter, site S0756.
						inpExprAtomicOpInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(inpExprAtomicOp.InputsGet(prgrm)[0])

						var inpExprAtomicOpInputArg *ast.CXArgument
						if inpExprAtomicOpInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
							// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
							// Now an arena getter, site S0758.
							inpExprAtomicOpInputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inpExprAtomicOpInputTypeSig.Meta))

							_, out = ast.ArgumentMake(prgrm, temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix), CurrentFile, inpExprCXLine.LineSourceIndex)
							if len(inpExprAtomicOpInputArg.Fields) == 0 {
								out.TypeSet(inpExprAtomicOpInputArg.Type)
								out.StructType = inpExprAtomicOpInputArg.StructType
								out.SizeBytes = inpExprAtomicOpInputArg.SizeBytes
								out.Type = inpExprAtomicOpInputArg.Type
								out.PointerTargetType = inpExprAtomicOpInputArg.PointerTargetType
							} else {
								// T{a: 1}.a is typed by its field, which is resolved later.
								out.TypeSet(valuetypes.UNDEFINED)
							}
							out.PreviouslyDeclared = true

							out.Package = inpExprAtomicOp.Package

							typeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, out)
						} else if inpExprAtomicOpInputTypeSig.Type == ast.TypeAtomic || inpExprAtomicOpInputTypeSig.Type == ast.TypeSliceAtomic && operandIndexed(prgrm, inpExprAtomicOpInputTypeSig) {
							argDetailsGid := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugAlloc()
							argDetails := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(argDetailsGid)
							argDetails.FileName = CurrentFile
							argDetails.FileLine = inpExprCXLine.LineSourceIndex
							argDetails.FileColumn = prgrm.CXProgramCompileErrorColumn(argDetails.FileName, argDetails.FileLine)
							_, outTypeSig := prgrm.CXTypeSignatureAlloc()
							outTypeSig.ArgDetails = argDetailsGid
							outTypeSig.NameGid = temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
							outTypeSig.Type = ast.TypeAtomic
							outTypeSig.Meta = inpExprAtomicOpInputTypeSig.Meta
							if inpExprAtomicOpInputTypeSig.Type == ast.TypeSliceAtomic {
								// An element of the slice placeholder of f()[i].
								outTypeSig.Meta = prgrm.CXTypeSignatureArrayFromArrayGet(inpExprAtomicOpInputTypeSig.Meta).Meta
							}
							outTypeSig.Package = inpExprAtomicOpInputTypeSig.Package
							outTypeSig.Offset = inpExprAtomicOpInputTypeSig.Offset

							typeSigIdx = outTypeSig.Index
						} else if inpExprAtomicOpInputTypeSig.Type == ast.TypePointerAtomic {
							argDetailsGid := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugAlloc()
							argDetails := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(argDetailsGid)
							argDetails.FileName = CurrentFile
							argDetails.FileLine = inpExprCXLine.LineSourceIndex
							argDetails.FileColumn = prgrm.CXProgramCompileErrorColumn(argDetails.FileName, argDetails.FileLine)
							_, outTypeSig := prgrm.CXTypeSignatureAlloc()
							outTypeSig.ArgDetails = argDetailsGid
							outTypeSig.NameGid = temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
							outTypeSig.Type = ast.TypePointerAtomic
							outTypeSig.Meta = inpExprAtomicOpInputTypeSig.Meta
							outTypeSig.Package = inpExprAtomicOpInputTypeSig.Package
							outTypeSig.Offset = inpExprAtomicOpInputTypeSig.Offset

							typeSigIdx = outTypeSig.Index
						} else if inpExprAtomicOpInputTypeSig.Type == ast.TypeSliceAtomic {
							// A whole slice result, as append(f(), v) passes it.
							_, outTypeSig := prgrm.CXTypeSignatureCopyAlloc(inpExprAtomicOpInputTypeSig)
							outTypeSig.NameGid = temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
							outTypeSig.Package = inpExprAtomicOp.Package

							typeSigIdx = outTypeSig.Index
						} else {
							CompileErrorStatementAdd(prgrm, "type is not known")
							return nil
						}

					} else {
						_, out = ast.ArgumentMake(prgrm, temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix), CurrentFile, inpExprCXLine.LineSourceIndex)
						argumentTypeCopy(out, inpExprAtomicOpOperatorOutputArg)
						out.PassBy = opcodetable.PassByValue

						if specs := inpExprAtomicOpOperatorOutputArg.DeclarationSpecifiers; inpExprAtomicOpOperatorOutputArg.StructType != nil && (len(specs) < 2 || specs[1] != opcodetable.DeclarationPointer) {
							// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
							// Now an arena getter, site S0768.
							inpExprPkg, err := prgrm.PackageFromArrayGet(inpExprAtomicOp.Package)
							if err != nil {
								CompileErrorStatementFailureAdd(prgrm, err)
								return nil
							}
							if strct, err := inpExprPkg.StructGet(prgrm, inpExprAtomicOpOperatorOutputArg.StructType.NameGid); err == nil {
								out.SizeBytes = strct.StructSizeGet(prgrm)
							}
						}
						out.PreviouslyDeclared = true
						out.Package = inpExprAtomicOp.Package

						typeSigIdx = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, out)
					}

					inpExprAtomicOp.OutputAdd(prgrm, typeSigIdx)
					expression.InputAdd(prgrm, typeSigIdx)
				} else if inpExprAtomicOpOperatorOutputTypeSig.Type == ast.TypeAtomic || inpExprAtomicOpOperatorOutputTypeSig.Type == ast.TypeArrayAtomic || inpExprAtomicOpOperatorOutputTypeSig.Type == ast.TypeSliceAtomic {
					_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(inpExprAtomicOpOperatorOutputTypeSig)
					newTypeSig.NameGid = temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
					newTypeSig.Package = inpExprAtomicOp.Package
					if newTypeSig.Type == ast.TypeSliceAtomic && newTypeSig.ArgDetails == ast.CXArgumentDebugGidNil {
						// A native []T result has no position, so it takes the call's.
						argDetailsGid := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugAlloc()
						argDetails := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(argDetailsGid)
						argDetails.FileName = CurrentFile
						argDetails.FileLine = inpExprCXLine.LineSourceIndex
						argDetails.FileColumn = prgrm.CXProgramCompileErrorColumn(argDetails.FileName, argDetails.FileLine)
						newTypeSig.ArgDetails = argDetailsGid
					}
					newTypeSigIdx := newTypeSig.Index

					inpExprAtomicOp.OutputAdd(prgrm, newTypeSigIdx)
					expression.InputAdd(prgrm, newTypeSigIdx)
				} else if inpExprAtomicOpOperatorOutputTypeSig.Type == ast.TypePointerAtomic {
					_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(inpExprAtomicOpOperatorOutputTypeSig)
					newTypeSig.NameGid = temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
					newTypeSig.Package = inpExprAtomicOp.Package
					newTypeSigIdx := newTypeSig.Index

					inpExprAtomicOp.OutputAdd(prgrm, newTypeSigIdx)
					expression.InputAdd(prgrm, newTypeSigIdx)
				} else if inpExprAtomicOpOperatorOutputTypeSig.Type == ast.TypeStruct || inpExprAtomicOpOperatorOutputTypeSig.Type == ast.TypePointerStruct || typeSignatureCollection(inpExprAtomicOpOperatorOutputTypeSig) {
					_, newTypeSig := prgrm.CXTypeSignatureCopyAlloc(inpExprAtomicOpOperatorOutputTypeSig)
					newTypeSig.NameGid = temporaryVariableNameGenerate(prgrm, opcodetable.LocalPrefix)
					newTypeSig.Package = inpExprAtomicOp.Package
					newTypeSigIdx := newTypeSig.Index

					inpExprAtomicOp.OutputAdd(prgrm, newTypeSigIdx)
					expression.InputAdd(prgrm, newTypeSigIdx)
				} else {
					CompileErrorStatementAdd(prgrm, "type is not known")
					return nil
				}

			}
			if argumentLast[i] && outputGiven {
				// The value of the argument is already in an output, as for a literal.
				typeSig := inpExprAtomicOp.OutputsGet(prgrm)[0]
				expression.InputAdd(prgrm, typeSig)
			}
			nestedExprs = append(nestedExprs, inpExpr)
		}
	}

	return append(nestedExprs, exprs...)
}

// checkSameNativeType checks if all the inputs of an expression are of the same type.
// It is used mainly to prevent implicit castings in arithmetic operations
func checkSameNativeType(prgrm *ast.CXProgram, expr *ast.CXExpression) error {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0776.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	if len(expression.InputsGet(prgrm)) < 1 {
		return errors.New("cannot perform arithmetic without operands")
	}

	var typeCode valuetypes.Code
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0777.
	expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
	if expressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0778.
		expressionInputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))

		typeCode = expressionInputArg.Type
		if expressionInputArg.Type == valuetypes.POINTER {
			typeCode = expressionInputArg.PointerTargetType
		}
	} else {
		typeCode = expressionInputTypeSig.TypeGet(prgrm)
	}

	for _, inputIdx := range expression.InputsGet(prgrm) {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0779.
		input := prgrm.CXTypeSignatureFromArrayGet(inputIdx)

		var inpType valuetypes.Code
		if input.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0780.
			inp := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(input.Meta))

			inpType = inp.Type
			if inp.Type == valuetypes.POINTER {
				inpType = inp.PointerTargetType
			}
		} else {
			inpType = input.TypeGet(prgrm)
		}

		if inpType != typeCode {
			return fmt.Errorf("operands are not of the same type: %s != %s", inpType.TypeName(), typeCode.TypeName())
		}

		typeCode = inpType
	}

	return nil
}

// OperatorExpressionOutputsSize sizes the untyped outputs of an operator from its
// inputs. checkOperatorSameType checks that the inputs have one type.
func OperatorExpressionOutputsSize(prgrm *ast.CXProgram, expr *ast.CXExpression) {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0781.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)

	if expr.UndTyped(prgrm) {
		for _, outputIdx := range expression.OutputsGet(prgrm) {
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0783.
			output := prgrm.CXTypeSignatureFromArrayGet(outputIdx)

			var outIdx ast.CXArgumentIndex
			if output.Type == ast.TypeCXArgumentDeprecate {
				outIdx = ast.CXArgumentIndex(output.Meta)

				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0784.
				out := prgrm.CXArgFromArrayGet(outIdx)

				sizeBytes := valuetypes.Pointer(1)
				if !ast.OpcodeOperatorComparison(expressionOperator.Opcode) {
					// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
					// Now an arena getter, site S0785.
					expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])

					var expressionInputArg *ast.CXArgument
					if expressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S0787.
						expressionInputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))

						sizeBytes = ast.ArgSizeGet(prgrm, expressionInputArg.AssignmentElementGet(prgrm))
					} else {
						sizeBytes = expressionInputTypeSig.SizeGet(prgrm, false)
					}
				}

				out.SizeBytes = sizeBytes
			} else if output.Type == ast.TypeAtomic || output.Type == ast.TypePointerAtomic {
				continue
			} else if output.Type == ast.TypeStruct {
				continue
			} else {
				CompileErrorStatementAdd(prgrm, "type is not known")
				return
			}
		}
	}
}

// sliceResultTemporaryTypeAdopt gives the temporary result of a []und
// built-in, as in len(append(s, v)), the slice type of its resolved input s.
func sliceResultTemporaryTypeAdopt(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator) {
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	if operator == nil || !operator.BuiltIn() || len(expression.InputsGet(prgrm)) == 0 || len(expression.OutputsGet(prgrm)) != 1 {
		return
	}
	operatorOutputs := operator.OutputsGet(prgrm)
	if len(operatorOutputs) != 1 {
		return
	}
	operatorOutput := prgrm.CXTypeSignatureFromArrayGet(operatorOutputs[0])
	if operatorOutput.Type != ast.TypeCXArgumentDeprecate {
		return
	}
	operatorOutputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(operatorOutput.Meta))
	if operatorOutputArg.Type != valuetypes.UNDEFINED || !declarationSpecifierFound(operatorOutputArg, opcodetable.DeclarationSlice) {
		return
	}
	output := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0])
	input := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
	if output.Type != ast.TypeCXArgumentDeprecate || !TemporaryVariable(prgrm, output.NameGid) {
		return
	}
	// The type x := s would give, so m[0] of an m [][]i32 is a []i32.
	t, ok := shortDeclarationCollectionValue(prgrm, input, false)
	if !ok || t.specs[len(t.specs)-1] != opcodetable.DeclarationSlice {
		return
	}
	out := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(output.Meta))
	out.Type, out.PointerTargetType, out.SizeBytes, out.StructType = t.typeCode, t.pointerTargetType, t.sizeBytes, t.structType
	out.DeclarationSpecifiers, out.Lengths = t.specs, t.lengths
	out.PassBy = opcodetable.PassByValue
}

// PointerStructsResolve checks and processes if any args is a pointer struct.
// The operands that index an argument or its fields are checked as well, so
// a[p.n] reads n through the pointer p, skycoin-cx#726.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and arrays of the program.
//	expr - the operator expression.
func PointerStructsResolve(prgrm *ast.CXProgram, expr *ast.CXExpression) {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0788.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	for _, argTypeSigIdx := range append(expression.InputsGet(prgrm), expression.OutputsGet(prgrm)...) {
		if !pointerStructResolve(prgrm, argTypeSigIdx) {
			return
		}
	}
}

// pointerStructResolve makes the operand argTypeSigIdx, and the operands that
// index it or its fields, read their fields through a struct pointer. It
// returns false after an operand of an unknown type.
func pointerStructResolve(prgrm *ast.CXProgram, argTypeSigIdx ast.CXTypeSignatureIndex) bool {
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0789.
	argTypeSig := prgrm.CXTypeSignatureFromArrayGet(argTypeSigIdx)

	var arg *ast.CXArgument
	switch argTypeSig.Type {
	case ast.TypeCXArgumentDeprecate:
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0791.
		arg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(argTypeSig.Meta))
	case ast.TypeAtomic, ast.TypePointerAtomic:
		return true
	case ast.TypeArrayAtomic, ast.TypePointerArrayAtomic, ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		return pointerStructIndexesResolve(prgrm, prgrm.CXTypeSignatureArrayFromArrayGet(argTypeSig.Meta).Indexes)
	case ast.TypeStruct:
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(argTypeSig.Meta)
		pointerFieldsDeref(prgrm, structDetails.Fields)
		return pointerStructFieldIndexesResolve(prgrm, structDetails.Fields)
	case ast.TypePointerStruct:
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S0792.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(argTypeSig.Meta)
		if len(structDetails.Fields) > 0 {
			argTypeSig.Deref = true
			pointerFieldsDeref(prgrm, structDetails.Fields)
		}
		return pointerStructFieldIndexesResolve(prgrm, structDetails.Fields)
	default:
		CompileErrorStatementAdd(prgrm, "type is not known")
		return false
	}

	pointerFieldsDeref(prgrm, arg.Fields)

	doesArgHaveDerefPointer := false
	for _, deref := range arg.DereferenceOperations {
		if deref == opcodetable.DerefPointer {
			doesArgHaveDerefPointer = true
		}
	}
	if arg.StructTyped() && arg.PointerTyped() && len(arg.Fields) > 0 && !doesArgHaveDerefPointer && !pointerTypeOfLastField(prgrm, arg) {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1679.
		prgrm.CXArgGet(ast.CXArgumentIndex(arg.Index)).DereferenceOperations = append(arg.DereferenceOperations, opcodetable.DerefPointer)
	}
	return pointerStructIndexesResolve(prgrm, arg.Indexes) && pointerStructFieldIndexesResolve(prgrm, arg.Fields)
}

// pointerStructIndexesResolve resolves each index operand of indexes as
// pointerStructResolve does.
func pointerStructIndexesResolve(prgrm *ast.CXProgram, indexes []ast.CXTypeSignatureIndex) bool {
	for _, indexIdx := range indexes {
		if !pointerStructResolve(prgrm, indexIdx) {
			return false
		}
	}
	return true
}

// pointerStructFieldIndexesResolve resolves the index operands of each field
// of fields as pointerStructResolve does.
func pointerStructFieldIndexesResolve(prgrm *ast.CXProgram, fields []ast.CXArgumentIndex) bool {
	for _, fldIdx := range fields {
		if !pointerStructIndexesResolve(prgrm, prgrm.CXArgFromArrayGet(fldIdx).Indexes) {
			return false
		}
	}
	return true
}

// pointerFieldsDeref makes a pointer field read through the pointer when another
// field follows, so a.p.x reads x of *a.p while a.p stays the pointer.
func pointerFieldsDeref(prgrm *ast.CXProgram, fields []ast.CXArgumentIndex) {
	for _, fldIdx := range fields[:max(len(fields)-1, 0)] {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0793.
		fld := prgrm.CXArgFromArrayGet(fldIdx)
		if fld.PointerTyped() && !derefOpFound(fld, opcodetable.DerefPointer) {
			fld.DereferenceOperations = append(fld.DereferenceOperations, opcodetable.DerefPointer)
		}
	}
}

// testExpressionResolve checks for the special case of test calls. `assert`, `test`, `panic` are operators where
// their first input's type needs to be the same as its second input's type. This can't be handled by
// `checkSameNativeType` because these test functions' third input parameter is always a `str`.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and arrays of the program.
//	exprs - the function's expressions.
//	currIndex - the index of the operator expression in exprs.
func testExpressionResolve(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0795.
	expression, err := prgrm.CXAtomicOpGet(exprs[currIndex].Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)

	if expressionOperator != nil {
		opCode := expressionOperator.Opcode
		if (opCode == opcodetable.OpAssert || opCode == opcodetable.OpTest || opCode == opcodetable.OpPanic) && len(expression.InputsGet(prgrm)) >= 2 {
			var inp1Type, inp2Type valuetypes.CXTypeName

			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0797.
			expressionInputFirstTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
			inp1Type = ast.FormattedTypeGet(prgrm, expressionInputFirstTypeSig)

			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0798.
			expressionInputSecondTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[1])
			inp2Type = ast.FormattedTypeGet(prgrm, expressionInputSecondTypeSig)
			if inp1Type != inp2Type {
				file, line := expressionLine(prgrm, exprs, currIndex)
				prgrm.CXProgramCompileErrorAddLine(ast.CompileErrorCodeInputTypesNotEqual, file, line, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, opcodetable.OpcodeNameOf(expressionOperator.Opcode)), ast.CompileErrorOperandIntern(prgrm, inp1Type), ast.CompileErrorOperandIntern(prgrm, inp2Type)})
			}
		}
	}
}

// checkIndexType throws an error if the type of `idx` is not `i32` or `i64`.
func checkIndexType(prgrm *ast.CXProgram, idxIdx ast.CXTypeSignatureIndex) {
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0799.
	idxTypeSig := prgrm.CXTypeSignatureFromArrayGet(idxIdx)
	var idxType valuetypes.CXTypeName

	idxType = ast.FormattedTypeGet(prgrm, idxTypeSig)
	if idxType != "i32" && idxType != "i64" {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeIndexType, idxTypeSig.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, idxType)})
	}
}

// indexOperandResolve gives the index operand idxIdx its offset, and then the
// operands of its own indexes, so the i of a[b[i]] is not left at offset 0.
func indexOperandResolve(prgrm *ast.CXProgram, symbolTable *SymbolTable, offset *valuetypes.Pointer, idxIdx ast.CXTypeSignatureIndex) {
	SymbolsTableUpdate(prgrm, symbolTable, idxIdx, offset, true)
	GiveOffset(prgrm, symbolTable, idxIdx)
	idxTypeSig := prgrm.CXTypeSignatureFromArrayGet(idxIdx)
	switch idxTypeSig.Type {
	case ast.TypeCXArgumentDeprecate:
		idxArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(idxTypeSig.Meta))
		for _, innerIdx := range idxArg.Indexes {
			indexOperandResolve(prgrm, symbolTable, offset, innerIdx)
			checkIndexType(prgrm, innerIdx)
		}
		for _, fldIdx := range idxArg.Fields {
			for _, innerIdx := range prgrm.CXArgFromArrayGet(fldIdx).Indexes {
				indexOperandResolve(prgrm, symbolTable, offset, innerIdx)
			}
		}
	case ast.TypeArrayAtomic, ast.TypePointerArrayAtomic, ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		// GiveOffset moved the indexes of an array or slice operand into its details.
		for _, innerIdx := range prgrm.CXTypeSignatureArrayFromArrayGet(idxTypeSig.Meta).Indexes {
			indexOperandResolve(prgrm, symbolTable, offset, innerIdx)
			checkIndexType(prgrm, innerIdx)
		}
	case ast.TypeStruct, ast.TypePointerStruct:
		for _, fldIdx := range prgrm.CXTypeSignatureStructFromArrayGet(idxTypeSig.Meta).Fields {
			for _, innerIdx := range prgrm.CXArgFromArrayGet(fldIdx).Indexes {
				indexOperandResolve(prgrm, symbolTable, offset, innerIdx)
			}
		}
	}
}

// ExpressionArgumentsResolve performs a series of checks and processes to an expresion's inputs and outputs.
// Some of these checks are: checking if a an input has not been declared, assign a relative offset to the argument,
// and calculate the correct size of the argument.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		symbols - a slice of string-CXArg map which corresponds to
//				  the scoping of the  CXArguments. Each element in the slice
//				  corresponds to a different scope. The innermost scope is
//				  the last element of the slice.
//	 offset - offset to use by statements (excluding inputs, outputs
//				 and receiver).
//	 fnIdx - the index of the function in the main CXFunction array.
//	 args - the expression arguments.
//	 expr - the expression.
//	 isInput - true if args are input arguments, false if they are output args.
func ExpressionArgumentsResolve(prgrm *ast.CXProgram, symbolTable *SymbolTable, offset *valuetypes.Pointer, fnIdx ast.CXFunctionGid, args []ast.CXTypeSignatureIndex, expr *ast.CXExpression, inputArguments bool) {
	fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)

	for _, typeSignatureIdx := range args {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0801.
		typeSignature := prgrm.CXTypeSignatureFromArrayGet(typeSignatureIdx)
		var argIdx ast.CXArgumentIndex
		if typeSignature.Type == ast.TypeCXArgumentDeprecate {
			argIdx = ast.CXArgumentIndex(typeSignature.Meta)
		} else {
			argIdx = -1
		}

		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0802.
		arg := prgrm.CXArgFromArrayGet(argIdx)

		if !inputArguments {
			RedeclaredCheck(prgrm, symbolTable, expr, typeSignatureIdx)
		}

		if !inputArguments {
			OperatorExpressionOutputsSize(prgrm, expr)
			sliceResultTemporaryTypeAdopt(prgrm, &prgrm.CXAtomicOps[expr.Index])
		}

		// TODO: Check how to remove PreviouslyDeclared field
		// maybe its only used by temp variables
		// TempVar always have PreviouslyDeclared=true
		typeSignatureName := typeSignature.NameGid
		localVariable := fn.LocalVariableDeclared(typeSignatureName)
		if (arg != nil && arg.PreviouslyDeclared) || TemporaryVariable(prgrm, typeSignatureName) || (arg == nil && localVariable) {
			SymbolsTableUpdate(prgrm, symbolTable, typeSignatureIdx, offset, false)
		} else {
			SymbolsTableUpdate(prgrm, symbolTable, typeSignatureIdx, offset, true)
		}

		GiveOffset(prgrm, symbolTable, typeSignatureIdx)
		ConstantAssignmentRefusal(prgrm, fn, typeSignatureIdx, !inputArguments)
		SliceDereferenceSet(prgrm, argIdx)

		if arg != nil {
			for _, idxIdx := range arg.Indexes {
				indexOperandResolve(prgrm, symbolTable, offset, idxIdx)
				checkIndexType(prgrm, idxIdx)
			}
			for _, fldIdx := range arg.Fields {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0803.
				fld := prgrm.CXArgFromArrayGet(fldIdx)
				for _, idxIdx := range fld.Indexes {
					indexOperandResolve(prgrm, symbolTable, offset, idxIdx)
				}
			}
		} else if typeSignature.Type == ast.TypeSliceAtomic {
			// The slice placeholder of f()[i] keeps its indexes in its details.
			for _, idxIdx := range prgrm.CXTypeSignatureArrayFromArrayGet(typeSignature.Meta).Indexes {
				SymbolsTableUpdate(prgrm, symbolTable, idxIdx, offset, true)
				GiveOffset(prgrm, symbolTable, idxIdx)
				checkIndexType(prgrm, idxIdx)
			}
		}
		PointerAdd(prgrm, fn, typeSignatureIdx)
	}
}

// pointerAdded checks if `sym` has already been added to `fn.ListOfPointers`.
// GCREACH: reads the GC root table ListOfPointers,
// see docs/GarbageCollector.md.
func pointerAdded(prgrm *ast.CXProgram, fn *ast.CXFunction, sym *ast.CXArgument) (found bool) {
	for _, ptr := range fn.ListOfPointers {
		if sym.NameGid == ptr.NameGid {
			if len(sym.Fields) == 0 && len(ptr.Fields) == 0 {
				found = true
				break
			}

			// Checking if we're referring to the same symbol and
			// same fields being accessed. For instance, `foo.bar` !=
			// `foo.car` as these will have different memory offset to
			// be considered by the garbage collector.
			if len(sym.Fields) > 0 &&
				len(sym.Fields) == len(ptr.Fields) &&
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now arena getters, sites S1680 S1681.
				prgrm.CXArgGet(ast.CXArgumentIndex(sym.Fields[len(sym.Fields)-1])).NameGid == prgrm.CXArgGet(ast.CXArgumentIndex(ptr.Fields[len(ptr.Fields)-1])).NameGid {
				found = true
				break
			}
		}
	}

	return found
}

// PointerAdd checks if `sym` or its last field, if a struct, behaves like a
// pointer (slice, pointer, string). If this is the case, `sym` is added to
// `fn.ListOfPointers` so the CX runtime does not have to determine this.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		fn - the function the sym belongs.
//	 typeSigIdx - the index of the type signature from the main CXTypeSignature array.
//
// GCREACH: adds GC roots to ListOfPointers,
// see docs/GarbageCollector.md.
func PointerAdd(prgrm *ast.CXProgram, fn *ast.CXFunction, typeSigIdx ast.CXTypeSignatureIndex) {
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0804.
	typeSig := prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)
	var sym *ast.CXArgument
	if typeSig.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0806.
		sym = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta))
	} else {
		return
	}

	// Ignore if it's a global variable.
	if sym.Offset >= prgrm.Stack.SizeBytes && !ast.OffsetEscaped(sym.Offset) {
		return
	}
	// We first need to check if we're going to add `sym` with fields.
	// If `sym` has fields, then we `return` and we don't add the root `sym`.
	// If `sym` has no fields, then we check if `sym` is a pointer and
	// we add it if it is.

	// Field symbol:
	// Checking if it is a pointer candidate and if it was already
	// added to the list.
	if len(sym.Fields) > 0 {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0807.
		field := prgrm.CXArgFromArrayGet(sym.Fields[len(sym.Fields)-1])
		if field.PointerTyped() && !pointerAdded(prgrm, fn, sym) {
			fn.ListOfPointers = append(fn.ListOfPointers, sym)
		}
	}
	// Root symbol:
	// Checking if it is a pointer candidate and if it was already
	// added to the list.
	if sym.PointerTyped() && !pointerAdded(prgrm, fn, sym) {
		if len(sym.Fields) > 0 {
			// A copy of sym without its fields, owned by fn.
			_, fieldlessSym := prgrm.CXArgumentAlloc()
			fieldlessSymIndex := fieldlessSym.Index
			*fieldlessSym = *sym
			fieldlessSym.Index = fieldlessSymIndex
			// OBJMODEL: state.CXArgumentMng.CXArgumentRelease(gid), phase 4 #326.
			// Now a dropped object, site S0809.
			fieldlessSym.Fields = nil
			fn.ListOfPointers = append(fn.ListOfPointers, fieldlessSym)
		} else {
			fn.ListOfPointers = append(fn.ListOfPointers, sym)
		}
	}
}

// fieldPointerDeref dereferences sym once more when its explicit
// dereferences and indexes leave a pointer to a struct, as (*pp).f does for
// a **T pp and (*s[0]).f for a []**T s.
func fieldPointerDeref(sym *ast.CXArgument, arg *ast.CXArgument) {
	if arg.StructType == nil || !derefOpFound(sym, opcodetable.DerefPointer) {
		return
	}
	specs := append([]int(nil), arg.DeclarationSpecifiers...)
	for _, deref := range sym.DereferenceOperations {
		if len(specs) == 0 {
			return
		}
		top := specs[len(specs)-1]
		switch {
		case deref == opcodetable.DerefPointer && top == opcodetable.DeclarationPointer:
		case (deref == opcodetable.DerefArray || deref == opcodetable.DerefSlice) && (top == opcodetable.DeclarationArray || top == opcodetable.DeclarationSlice):
		default:
			return
		}
		specs = specs[:len(specs)-1]
	}
	if len(specs) == 2 && specs[0] == opcodetable.DeclarationStruct && specs[1] == opcodetable.DeclarationPointer {
		sym.DereferenceOperations = append(sym.DereferenceOperations, opcodetable.DerefPointer)
	}
}

// RedeclaredCheck checks if `expr` represents a variable declaration and then checks if an
// instance of that variable has already been declared.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		symbols - a slice of string-CXArg map which corresponds to
//				  the scoping of the  CXArguments. Each element in the slice
//				  corresponds to a different scope. The innermost scope is
//				  the last element of the slice.
//	 expr - the expression.
//	 typeSigIdx - the index of the type signature from the main CXTypeSignature array.
func RedeclaredCheck(prgrm *ast.CXProgram, symbolTable *SymbolTable, expr *ast.CXExpression, typeSigIdx ast.CXTypeSignatureIndex) {
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0810.
	typeSig := prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0811.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)

	if expressionOperator == nil && len(expression.OutputsGet(prgrm)) > 0 && len(expression.InputsGet(prgrm)) == 0 {
		if len(symbolTable.symbolsIndex) == 0 {
			CompileErrorStatementAdd(prgrm, "a declaration outside every block")
			return
		}
		lastIdx := len(symbolTable.symbolsIndex) - 1

		// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
		// Now an arena getter, site S0813.
		symPkg, err := prgrm.PackageFromArrayGet(typeSig.Package)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}

		_, found := (symbolTable.symbolsIndex)[lastIdx][SymbolTableKey{SymbolTableKeyPackage: symPkg.NameGid, SymbolTableKeyName: typeSig.NameGid}]
		switch expr.ExpressionType {
		case ast.CXExpressionTypeShortDeclarationShared, ast.CXExpressionTypeShortDeclarationSharedLast:
			// https://go.dev/ref/spec#Short_variable_declarations
			if !symbolTable.shortDeclarationOpen {
				symbolTable.shortDeclarationFirst, symbolTable.shortDeclarationOpen = typeSig.ArgDetails, true
			}
			symbolTable.shortDeclarationNew = symbolTable.shortDeclarationNew || !found
			if expr.ExpressionType == ast.CXExpressionTypeShortDeclarationSharedLast {
				if !symbolTable.shortDeclarationNew {
					prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeShortDeclarationNoNew, symbolTable.shortDeclarationFirst, ast.CompileErrorOperands{})
				}
				symbolTable.shortDeclarationNew = false
				symbolTable.shortDeclarationOpen = false
			}
		default:
			if found {
				prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeRedeclared, typeSig.ArgDetails, ast.CompileErrorOperands{int64(typeSig.NameGid)})
			}
		}
	}
}

// GoTosResolve sets the ThenDelta value if the expression is a goto.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//	 exprs - slice of expressions.
func GoTosResolve(prgrm *ast.CXProgram, exprs []ast.CXExpression) {
	for i, expr := range exprs {
		expression, _, err := prgrm.OperationGet(&expr)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}
		expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
		expressionOperatorInputs := expressionOperator.InputsGet(prgrm)
		expressionOperatorOutputs := expressionOperator.OutputsGet(prgrm)

		opGotoFn := ast.NativeFunctionOf(prgrm, opcodetable.OpGoto)
		opGoto := false
		if expressionOperator != nil && expressionOperator.Opcode == opGotoFn.Opcode && len(expressionOperatorInputs) == len(opGotoFn.Inputs) && len(expressionOperatorOutputs) == len(opGotoFn.Outputs) {
			opGoto = true
		}
		if opGoto {
			// then it's a goto
			labelFound := false
			for j, e := range exprs {
				expressionToGoTo, _, err := prgrm.OperationGet(&e)
				if err != nil {
					CompileErrorStatementFailureAdd(prgrm, err)
					return
				}

				if expressionToGoTo.Label == expression.Label && i != j {
					// ElseDelta is used because arg's default val is false
					expression.ThenDelta = j - i - 1
					labelFound = true
					break
				}
			}
			// A return jumps past the end with a generated label and no target.
			if !labelFound && !bytes.HasPrefix(prgrm.CXProgramNameBytes(expression.Label), []byte(opcodetable.LabelPrefix)) {
				file, line := expressionLine(prgrm, exprs, i)
				prgrm.CXProgramCompileErrorAddLine(ast.CompileErrorCodeGotoLabelMissing, file, line, ast.CompileErrorOperands{int64(expression.Label)})
			}
		}
	}
}

// FunctionExpressionsAdd add all expressions to the function.
func FunctionExpressionsAdd(prgrm *ast.CXProgram, fnIdx ast.CXFunctionGid, exprs []ast.CXExpression) {
	fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)
	for _, expr := range exprs {
		fn.ExpressionAdd(prgrm, &expr)
	}
}

// expressionOperatorName is the name of a built-in operator or a function.
func expressionOperatorName(prgrm *ast.CXProgram, operator *ast.CXFunction) ast.CXOperatorName {
	if operator.BuiltIn() && !operator.FunctionValueCall() {
		return ast.CXOperatorName(operator.BuiltInName())
	}
	return ast.CXOperatorName(prgrm.CXProgramNameText(operator.NameGid))
}

func checkMatchParamTypes(prgrm *ast.CXProgram, expr *ast.CXExpression, expected, received []ast.CXTypeSignatureIndex, inputsChecked bool) {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0816.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)

	for i, expectedTypeSigIdx := range expected {
		var receivedType, expectedType valuetypes.CXTypeName

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0818.
		expectedTypeSig := prgrm.CXTypeSignatureFromArrayGet(expectedTypeSigIdx)
		// An atomic expected type is neither a pointer argument nor undefined.
		var expectedPointer, expectedUndefined, expectedSlice bool
		if expectedTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0820.
			expectedArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expectedTypeSig.Meta))
			expectedPointer = expectedArg.PointerTyped()
			expectedUndefined = expectedArg.Type == valuetypes.UNDEFINED
			expectedSlice = expectedUndefined && declarationSpecifierFound(expectedArg, opcodetable.DeclarationSlice)
			if expectedArg.Type == valuetypes.FUNC && !functionTypeDeclared(expectedArg) {
				// functionReferenceInputsResolve checked it and made it an i64.
				continue
			}
		}
		expectedType = ast.FormattedTypeGet(prgrm, expectedTypeSig)

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0821.
		receivedTypeSig := prgrm.CXTypeSignatureFromArrayGet(received[i])
		receivedType = ast.FormattedTypeGet(prgrm, receivedTypeSig)
		if inputsChecked && !(expr.TypeMethodCall() && i == 0) {
			receivedType = valueFormattedType(prgrm, receivedTypeSig)
		}

		// MethodCallResolve passes a receiver by reference to a pointer receiver.
		if inputsChecked && expr.TypeMethodCall() && i == 0 && (expectedPointer || expectedTypeSig.Type == ast.TypePointerStruct) && (receivedType == "" || receivedType[0] != '*') {
			if expectedType != "" && expectedType[0] == '*' {
				expectedType = expectedType[1:]
			}
		}

		// A pointer or other non-slice where append, gl.BufferData and the other
		// []T built-ins take a slice (skycoin-cx#52).
		if inputsChecked && expectedSlice && receivedType != "" && !strings.HasPrefix(string(receivedType), "[]") {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeSliceArgumentType, receivedTypeSig.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, expressionOperatorName(prgrm, expressionOperator)), ast.CompileErrorOperandIntern(prgrm, receivedType)})
		}

		if expectedType != receivedType && !expectedUndefined {
			opName := expressionOperatorName(prgrm, expressionOperator)

			if inputsChecked {
				prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeFunctionInputType, receivedTypeSig.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, opName), ast.CompileErrorOperandIntern(prgrm, expectedType), ast.CompileErrorOperandIntern(prgrm, receivedType)})
			} else {
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0822.
				expressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[i])
				// A call element of a []T literal writes its result to the element.
				if bytes.HasPrefix(prgrm.CXProgramNameBytes(expressionOutputTypeSig.NameGid), []byte(opcodetable.ElementPrefix)) {
					prgrm.CXProgramCompileErrorAddDebug(literalElementTypeCode(prgrm, expressionOutputTypeSig.NameGid), expressionOutputTypeSig.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, expectedType), ast.CompileErrorOperandIntern(prgrm, receivedType)})
					continue
				}
				prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeFunctionReceiverType, expressionOutputTypeSig.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, opName), ast.CompileErrorOperandIntern(prgrm, expectedType), ast.CompileErrorOperandIntern(prgrm, receivedType)})

			}

		}

		var expressionOutputTypeSig *ast.CXTypeSignature
		if expressionOperator.Opcode == opcodetable.OpIdentity {
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0823.
			expressionOutputTypeSig = prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0])
		}
		// In the case of assignment we need to check that the input's type matches the output's type.
		// FIXME: There are some expressions added by the cxgo where temporary variables are used.
		// These temporary variables' types are not properly being set. That's why we use !cxcore.TemporaryVariable to
		// exclude these cases for now.
		if expressionOperator.Opcode == opcodetable.OpIdentity && !TemporaryVariable(prgrm, expressionOutputTypeSig.NameGid) {
			var outType, inpType valuetypes.CXTypeName

			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0824.
			expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
			inpType = valueFormattedType(prgrm, expressionInputTypeSig)

			var expressionOutputArg *ast.CXArgument
			expressionOutputTypeSigName := expressionOutputTypeSig.NameGid
			if expressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0826.
				expressionOutputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionOutputTypeSig.Meta))
				expressionOutputTypeSigName = expressionOutputArg.AssignmentElementGet(prgrm).NameGid
			}

			outType = assignmentTargetFormattedType(prgrm, expressionOutputTypeSig)

			// We use `isInputs` to only print the error once.
			// Otherwise we'd print the error twice: once for the input and again for the output
			if inpType != outType && inputsChecked {
				targetName := StripNameNumber(prgrm, expressionOutputTypeSigName)
				if bytes.HasPrefix(prgrm.CXProgramNameBytes(targetName), []byte(opcodetable.ElementPrefix)) {
					// The element of a []T literal is at the element start.
					prgrm.CXProgramCompileErrorAddDebug(literalElementTypeCode(prgrm, targetName), expressionOutputTypeSig.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, inpType), ast.CompileErrorOperandIntern(prgrm, outType)})
				} else {
					code, operands := assignValueTypeError(prgrm, inpType, targetName, outType)
					prgrm.CXProgramCompileErrorAddDebug(code, expressionInputTypeSig.ArgDetails, operands)
				}
			}

		}
	}
}

// expressionInputCountCheck records a call with a wrong number of inputs and
// returns false.
func expressionInputCountCheck(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator, expressionOperatorInputs []ast.CXTypeSignatureIndex, exprCXLine *ast.CXLine, labelTaken bool) bool {
	// checking if number of inputs is not the same as the required number of inputs
	if len(expression.InputsGet(prgrm)) == len(expressionOperatorInputs) {
		return true
	}

	// goto, break and continue declare no inputs and take a label
	if labelTaken && len(expressionOperatorInputs) == 0 {
		return true
	}

	// if the last input is of type undefined then it might be a variadic function, such as printf
	if len(expressionOperatorInputs) > 0 && len(expression.InputsGet(prgrm)) > len(expressionOperatorInputs) {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0827.
		lastTypeSig := prgrm.CXTypeSignatureFromArrayGet(expressionOperatorInputs[len(expressionOperatorInputs)-1])
		switch lastTypeSig.Type {
		case ast.TypeCXArgumentDeprecate:
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0828.
			if prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(lastTypeSig.Meta)).Type == valuetypes.UNDEFINED {
				return true
			}
		case ast.TypeAtomic:
			if valuetypes.Code(lastTypeSig.Meta) == valuetypes.UNDEFINED {
				return true
			}
		}
	}

	// then we need to be strict in the number of inputs
	expectedCount, receivedCount := len(expressionOperatorInputs), len(expression.InputsGet(prgrm))
	if prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee).FunctionValueCall() {
		// The function value f of f(x) is not an input the call names.
		expectedCount, receivedCount = expectedCount-1, receivedCount-1
	}
	prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeOperatorInputCount, exprCXLine.FileName, exprCXLine.LineSourceIndex, exprCXLine.LineColumn, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, expression.OperatorNameGet(prgrm)), int64(expectedCount), int64(receivedCount)})
	return false
}

// expressionOutputCountCheck records a call with a wrong number of receivers
// and returns false.
func expressionOutputCountCheck(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator, expressionOperatorOutputs []ast.CXTypeSignatureIndex, exprCXLine *ast.CXLine) bool {
	// checking if number of outputs is not the same as the required number of outputs
	if len(expression.OutputsGet(prgrm)) != len(expressionOperatorOutputs) {
		prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeOperatorOutputCount, exprCXLine.FileName, exprCXLine.LineSourceIndex, exprCXLine.LineColumn, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, expression.OperatorNameGet(prgrm)), int64(len(expressionOperatorOutputs)), int64(len(expression.OutputsGet(prgrm)))})
		return false
	}
	return true
}

// TypesCheck checks if the expected types are provided and outputted
// correctly. It returns false after a call with a wrong number of inputs or
// receivers, whose other checks would index past its arguments.
func TypesCheck(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) bool {
	expression, err := prgrm.CXAtomicOpFromExpressionsGet(exprs, currIndex)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return false
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	exprCXLine, _ := prgrm.PreviousCXLineGet(exprs, currIndex)

	if expressionOperator != nil {
		expressionOperatorInputs := expressionOperator.InputsGet(prgrm)
		expressionOperatorOutputs := expressionOperator.OutputsGet(prgrm)

		// A call with the wrong inputs reports that alone, not its receivers too.
		labelTaken := expressionOperator.BuiltIn() && (expressionOperator.Opcode == opcodetable.OpGoto || expressionOperator.Opcode == opcodetable.OpBreak || expressionOperator.Opcode == opcodetable.OpContinue)
		if !expressionInputCountCheck(prgrm, expression, expressionOperatorInputs, exprCXLine, labelTaken) || !expressionOutputCountCheck(prgrm, expression, expressionOperatorOutputs, exprCXLine) {
			return false
		}
	}

	if expressionOperator != nil && expressionOperator.BuiltIn() && expressionOperator.Opcode == opcodetable.OpIdentity {
		for i := range expression.InputsGet(prgrm) {
			var expectedType valuetypes.CXTypeName
			var receivedType valuetypes.CXTypeName

			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0830.
			expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[i])
			if expressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0831.
				expressionInputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))

				if expressionInputArg.AssignmentElementGet(prgrm).StructType != nil {
					// then it's custom type
					receivedType = valuetypes.CXTypeName(prgrm.CXProgramNameText(expressionInputArg.AssignmentElementGet(prgrm).StructType.NameGid))
				} else {
					// then it's native type
					receivedType = expressionInputArg.AssignmentElementGet(prgrm).Type.TypeName()

					if expressionInputArg.AssignmentElementGet(prgrm).Type == valuetypes.POINTER {
						receivedType = expressionInputArg.AssignmentElementGet(prgrm).PointerTargetType.TypeName()
					}
				}

			} else {
				receivedType = expressionInputTypeSig.TypeStringGet(prgrm)
			}

			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0832.
			expressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[i])
			var expressionOutputArg *ast.CXArgument
			// baseOutputArg is the struct of a struct literal, expressionOutputArg its field.
			var baseOutputArg *ast.CXArgument
			if expressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0834.
				expressionOutputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionOutputTypeSig.Meta))
				baseOutputArg = expressionOutputArg
				expressionOutputArg = expressionOutputArg.AssignmentElementGet(prgrm)

				if expressionOutputArg.StructType != nil {
					// then it's custom type
					expectedType = valuetypes.CXTypeName(prgrm.CXProgramNameText(expressionOutputArg.StructType.NameGid))
				} else {
					// then it's native type
					expectedType = expressionOutputArg.Type.TypeName()

					if expressionOutputArg.Type == valuetypes.POINTER {
						expectedType = expressionOutputArg.PointerTargetType.TypeName()
					}
				}
			} else {
				expectedType = expressionOutputTypeSig.TypeStringGet(prgrm)
			}

			if receivedType != expectedType {
				if exprs[currIndex].TypeStructLiteral() && baseOutputArg != nil && baseOutputArg.StructType != nil && len(baseOutputArg.Fields) > 0 {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S0835.
					prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeStructLiteralFieldType, expressionOutputTypeSig.ArgDetails, ast.CompileErrorOperands{int64(prgrm.CXArgFromArrayGet(baseOutputArg.Fields[len(baseOutputArg.Fields)-1]).NameGid), int64(baseOutputArg.StructType.NameGid), ast.CompileErrorOperandIntern(prgrm, expectedType), ast.CompileErrorOperandIntern(prgrm, receivedType)})
				} else if TemporaryVariable(prgrm, expressionOutputTypeSig.NameGid) || ShortCircuitJumpCheck(prgrm, exprs, currIndex) {
					// Otherwise checkMatchParamTypes reports the full types below.
					prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeAssignSymbolType, expressionOutputTypeSig.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, receivedType), int64(expressionOutputTypeSig.NameGid), ast.CompileErrorOperandIntern(prgrm, expectedType)})
				}
			}

		}
	}

	// then it's a function call and not a declaration
	if expressionOperator != nil && !ShortCircuitJumpCheck(prgrm, exprs, currIndex) {
		// checking inputs matching operator's inputs
		checkMatchParamTypes(prgrm, &exprs[currIndex], expressionOperator.InputsGet(prgrm), expression.InputsGet(prgrm), true)

		// checking outputs matching operator's outputs
		checkMatchParamTypes(prgrm, &exprs[currIndex], expressionOperator.OutputsGet(prgrm), expression.OutputsGet(prgrm), false)
	}
	return true
}

// StringAssignmentPassBySet sets the args PassBy to PassByValue if the type is string.
func StringAssignmentPassBySet(prgrm *ast.CXProgram, expr *ast.CXExpression) {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0836.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	expressionOperatorInputs := expressionOperator.InputsGet(prgrm)
	expressionOperatorOutputs := expressionOperator.OutputsGet(prgrm)

	opIdentFn := ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity)
	opIdent := false
	if expressionOperator != nil && expressionOperator.Opcode == opIdentFn.Opcode && len(expressionOperatorInputs) == len(opIdentFn.Inputs) && len(expressionOperatorOutputs) == len(opIdentFn.Outputs) {
		opIdent = true
	}
	if opIdent {
		for i, outputIdx := range expression.OutputsGet(prgrm) {
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0838.
			output := prgrm.CXTypeSignatureFromArrayGet(outputIdx)

			// Only a CXArgument can hold a str value, typed signatures are never strings.
			if output.Type != ast.TypeCXArgumentDeprecate {
				continue
			}
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0839.
			out := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(output.Meta))

			if len(expression.InputsGet(prgrm)) > i {
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0840.
				expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[i])
				if expressionInputTypeSig.Type != ast.TypeCXArgumentDeprecate {
					continue
				}
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0841.
				expressionInputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))

				out = out.AssignmentElementGet(prgrm)
				inp := expressionInputArg.AssignmentElementGet(prgrm)

				if out.Type == valuetypes.STR && out.NameGid != stringpool.StringGidNil &&
					inp.Type == valuetypes.STR && inp.NameGid != stringpool.StringGidNil {
					out.PassBy = opcodetable.PassByValue
				}
			}
		}
	}
}

// ProcessReferenceAssignment checks if the reference of a symbol can be assigned to the expression's output.
// For example: `var foo i32; var bar i32; bar = &foo` is not valid.
// func ProcessReferenceAssignment(prgrm *ast.CXProgram, expr *ast.CXExpression) {
// 	expression, err := prgrm.CXAtomicOpGet(expr.Index)
// 	if err != nil {
// 		panic(err)
// 	}

// 	for _, outIdx := range expression.Outputs {
// 		out := prgrm.CXArgFromArrayGet(outIdx)
// 		elt := out.AssignmentElementGet(prgrm)
// 		if elt.PassBy == constants.PassByReference &&
// 			!declarationSpecifierFound(elt, constants.DeclarationPointer) &&
// 			elt.PointerTargetType != types.STR && elt.Type != types.STR && !elt.SliceTyped {
// 			println(ast.CompilationError(prgrm.CXProgramSourceFileText(CurrentFile), LineNo), "invalid reference assignment", elt.Name)
// 		}
// 	}

// }

// ShortDeclarationComplete sets proper values if the expr is a short declaration.
func ShortDeclarationComplete(prgrm *ast.CXProgram, expr *ast.CXExpression, expressions []ast.CXExpression, idx int, offset *valuetypes.Pointer) {
	if len(expressions) <= 1 {
		return
	}

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0842.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	var expressionOutputArgType valuetypes.Code
	if len(expression.OutputsGet(prgrm)) > 0 {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0843.
		expressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0])
		if expressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0844.
			expressionOutputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionOutputTypeSig.Meta))
			expressionOutputArgType = expressionOutputArg.Type
		} else {
			expressionOutputArgType = expressionOutputTypeSig.TypeGet(prgrm)
		}
	}

	// process short declaration
	if len(expression.OutputsGet(prgrm)) > 0 && len(expression.InputsGet(prgrm)) > 0 && expressionOutputArgType == valuetypes.IDENTIFIER && !expr.TypeStructLiteral() && !parseOperator(prgrm, expr) {
		prevExpression, err := prgrm.PreviousCXAtomicOpFromExpressionsGet(expressions, idx-1)
		// An undeclared target, reported already, has no declaration of its name
		// before it, though the expression before it may declare another name.
		if err != nil || len(prevExpression.OutputsGet(prgrm)) == 0 {
			return
		}
		prevName := prgrm.CXTypeSignatureFromArrayGet(prevExpression.OutputsGet(prgrm)[0]).NameGid
		if StripNameNumber(prgrm, prevName) != StripNameNumber(prgrm, prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0]).NameGid) {
			return
		}

		var argType, argPointerTargetType valuetypes.Code
		var argSizeBytes valuetypes.Pointer
		var argStructType *ast.CXStruct
		if expr.TypeMethodCall() {

			expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
			expressionOperatorOutputs := expressionOperator.OutputsGet(prgrm)
			if len(expressionOperatorOutputs) == 0 {
				return
			}
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0846.
			expressionOperatorOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expressionOperatorOutputs[0])

			if expressionOperatorOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0847.
				expressionOperatorOutputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionOperatorOutputTypeSig.Meta))
				argType = expressionOperatorOutputArg.Type
				argPointerTargetType = expressionOperatorOutputArg.PointerTargetType
				argSizeBytes = expressionOperatorOutputArg.SizeBytes
			} else if expressionOperatorOutputTypeSig.Type == ast.TypeAtomic {
				argType = valuetypes.Code(expressionOperatorOutputTypeSig.Meta)
				argSizeBytes = valuetypes.Code(expressionOperatorOutputTypeSig.Meta).Size()
			} else if expressionOperatorOutputTypeSig.Type == ast.TypePointerAtomic {
				argType = valuetypes.Code(expressionOperatorOutputTypeSig.Meta)
				argSizeBytes = valuetypes.Code(expressionOperatorOutputTypeSig.Meta).Size()
			} else {
				CompileErrorStatementAdd(prgrm, "type is not known")
				return
			}
		} else {
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0848.
			expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
			if t, ok := shortDeclarationPointerType(prgrm, expressionInputTypeSig); ok && shortDeclarationCollectionSet(prgrm, prevExpression, expression, t, offset) {
				return
			}
			if t, ok := shortDeclarationCollectionType(prgrm, expressionInputTypeSig); ok && shortDeclarationCollectionSet(prgrm, prevExpression, expression, t, offset) {
				return
			}
			if expressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0849.
				expressionInputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))
				argType = expressionInputArg.Type
				argPointerTargetType = expressionInputArg.PointerTargetType
				argSizeBytes = expressionInputArg.SizeBytes
				if len(expressionInputArg.Fields) > 0 {
					// x := s.f has the size of f, not of s, which it would copy whole.
					argSizeBytes = ast.ArgSizeGet(prgrm, expressionInputArg)
					if field := expressionInputArg.AssignmentElementGet(prgrm); field.Type == valuetypes.STRUCT && field.StructType != nil && len(field.Indexes) >= len(field.Lengths) {
						argStructType = field.StructType
					}
				}
				// A variable declared from a struct literal has the type of a field.
				if expressionInputArg.StructType != nil && len(expressionInputArg.Fields) == 0 && len(expressionInputArg.Lengths) == 0 && expressionInputArg.Type != valuetypes.POINTER {
					argType, argSizeBytes, argStructType = valuetypes.STRUCT, expressionInputArg.StructType.StructSizeGet(prgrm), expressionInputArg.StructType
				}
			} else if expressionInputTypeSig.Type == ast.TypeAtomic {
				argType = valuetypes.Code(expressionInputTypeSig.Meta)
				argSizeBytes = valuetypes.Code(expressionInputTypeSig.Meta).Size()
			} else if expressionInputTypeSig.Type == ast.TypePointerAtomic {
				argType = valuetypes.Code(expressionInputTypeSig.Meta)
				argSizeBytes = valuetypes.Code(expressionInputTypeSig.Meta).Size()
			} else if expressionInputTypeSig.Type == ast.TypeArrayAtomic {
				// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
				// Now an arena getter, site S0850.
				arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(expressionInputTypeSig.Meta)
				argType = valuetypes.Code(arrDetails.Meta)
				argSizeBytes = valuetypes.Code(arrDetails.Meta).Size()
			} else if expressionInputTypeSig.Type == ast.TypeSliceAtomic {
				// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
				// Now an arena getter, site S0851.
				sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(expressionInputTypeSig.Meta)
				argType = valuetypes.Code(sliceDetails.Meta)
				argSizeBytes = valuetypes.Code(sliceDetails.Meta).Size()
			} else if expressionInputTypeSig.Type == ast.TypeStruct || expressionInputTypeSig.Type == ast.TypePointerStruct {
				argType, argPointerTargetType, argSizeBytes, argStructType = shortDeclarationStructValue(prgrm, expressionInputTypeSig)
			} else {
				CompileErrorStatementAdd(prgrm, "type is not known")
				return
			}
		}

		// x := &v declares a pointer to the type of v.
		reference := !expr.TypeMethodCall() && shortDeclarationReference(prgrm, prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0]), argType)

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0852.
		prevExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(prevExpression.OutputsGet(prgrm)[0])
		var relocatedOffset valuetypes.Pointer
		relocated := false
		var prevExpressionOutputIdx ast.CXArgumentIndex
		if prevExpressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			prevExpressionOutputIdx = ast.CXArgumentIndex(prevExpressionOutputTypeSig.Meta)
			reservedSizeBytes := ast.ArgSizeGet(prgrm, prgrm.CXArgGet(prevExpressionOutputIdx))

			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1682.
			prgrm.CXArgGet(ast.CXArgumentIndex(prevExpressionOutputIdx)).Type = argType
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1683.
			prgrm.CXArgGet(ast.CXArgumentIndex(prevExpressionOutputIdx)).PointerTargetType = argPointerTargetType
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1684.
			prgrm.CXArgGet(ast.CXArgumentIndex(prevExpressionOutputIdx)).SizeBytes = argSizeBytes
			shortDeclarationStructTypeSet(prgrm.CXArgGet(prevExpressionOutputIdx), argType, argStructType)
			if argType == valuetypes.FUNC && !expr.TypeMethodCall() {
				shortDeclarationFunctionTypeSet(prgrm, prgrm.CXArgGet(prevExpressionOutputIdx), prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0]))
			}
			if reference {
				shortDeclarationPointerSet(prgrm.CXArgGet(prevExpressionOutputIdx))
			}
			// A value larger than the frame slot reserved for the declaration moves it.
			if declSizeBytes := ast.ArgSizeGet(prgrm, prgrm.CXArgGet(prevExpressionOutputIdx)); declSizeBytes > reservedSizeBytes {
				relocated, relocatedOffset = true, *offset
				prgrm.CXArgGet(prevExpressionOutputIdx).Offset = relocatedOffset
				prevExpressionOutputTypeSig.Offset = relocatedOffset
				updateSymbolsTableOffsetAdd(prgrm, prevExpressionOutputTypeSig, offset, declSizeBytes)
			}
		} else if prevExpressionOutputTypeSig.Type == ast.TypeAtomic {
			prevExpressionOutputTypeSig.Meta = int(argType)
		} else if prevExpressionOutputTypeSig.Type == ast.TypePointerAtomic {
			prevExpressionOutputTypeSig.Meta = int(argType)
		} else if prevExpressionOutputTypeSig.Type == ast.TypeArrayAtomic {
			// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
			// Now an arena getter, site S0853.
			arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(prevExpressionOutputTypeSig.Meta)
			arrDetails.Meta = int(argType)

		} else if prevExpressionOutputTypeSig.Type == ast.TypeSliceAtomic {
			// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
			// Now an arena getter, site S0854.
			sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(prevExpressionOutputTypeSig.Meta)
			sliceDetails.Meta = int(argType)

		} else {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return
		}

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0855.
		expressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0])
		if expressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			expressionOutputIdx := ast.CXArgumentIndex(expressionOutputTypeSig.Meta)

			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1685.
			prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).Type = argType
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1686.
			prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).PointerTargetType = argPointerTargetType
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1687.
			prgrm.CXArgGet(ast.CXArgumentIndex(expressionOutputIdx)).SizeBytes = argSizeBytes
			shortDeclarationStructTypeSet(prgrm.CXArgGet(expressionOutputIdx), argType, argStructType)
			if argType == valuetypes.FUNC && !expr.TypeMethodCall() {
				shortDeclarationFunctionTypeSet(prgrm, prgrm.CXArgGet(expressionOutputIdx), prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0]))
			}
			if reference {
				shortDeclarationPointerSet(prgrm.CXArgGet(expressionOutputIdx))
			}
			if relocated {
				prgrm.CXArgGet(expressionOutputIdx).Offset = relocatedOffset
				expressionOutputTypeSig.Offset = relocatedOffset
			}
		} else if expressionOutputTypeSig.Type == ast.TypeAtomic {
			expressionOutputTypeSig.Meta = int(argType)
		} else if expressionOutputTypeSig.Type == ast.TypePointerAtomic {
			expressionOutputTypeSig.Meta = int(argType)
		} else if expressionOutputTypeSig.Type == ast.TypeArrayAtomic {
			// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
			// Now an arena getter, site S0856.
			arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(expressionOutputTypeSig.Meta)
			arrDetails.Meta = int(argType)
		} else if expressionOutputTypeSig.Type == ast.TypeSliceAtomic {
			// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
			// Now an arena getter, site S0857.
			sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(expressionOutputTypeSig.Meta)
			sliceDetails.Meta = int(argType)
		} else {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return
		}
	}
}

// SliceDereferenceSet sets DereferenceOperations if the arg is a slice.
func SliceDereferenceSet(prgrm *ast.CXProgram, inpIdx ast.CXArgumentIndex) {
	if inpIdx == -1 {
		return
	}

	// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
	// Now an arena getter, site S0858.
	inp := prgrm.CXArgFromArrayGet(inpIdx)

	var elt *ast.CXArgument
	if len(inp.Fields) > 0 {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0860.
		elt = prgrm.CXArgFromArrayGet(inp.Fields[len(inp.Fields)-1])
	} else {
		elt = inp
	}

	// *ps[i] on a []*T dereferences the element, which is not a slice.
	if elt.SliceTyped() && len(elt.Indexes) < len(elt.Lengths) && len(elt.DereferenceOperations) > 0 && elt.DereferenceOperations[len(elt.DereferenceOperations)-1] == opcodetable.DerefPointer {
		elt.DereferenceOperations = elt.DereferenceOperations[:len(elt.DereferenceOperations)-1]
		return
	}

	if elt.SliceTyped() && len(elt.DereferenceOperations) > 0 && len(inp.Fields) == 0 {
		return
		// elt.DereferenceOperations = append([]int{cxcore.DerefPointer}, elt.DereferenceOperations...)
	}
}

// ProcessSliceAssignent sets correct values for slice assignment expressions.
func SliceAssignmentComplete(prgrm *ast.CXProgram, expr *ast.CXExpression) {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0861.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	expressionOperatorInputs := expressionOperator.InputsGet(prgrm)
	expressionOperatorOutputs := expressionOperator.OutputsGet(prgrm)

	opIdentFn := ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity)
	opIdent := false
	if expressionOperator != nil && expressionOperator.Opcode == opIdentFn.Opcode && len(expressionOperatorInputs) == len(opIdentFn.Inputs) && len(expressionOperatorOutputs) == len(opIdentFn.Outputs) {
		opIdent = true
	}

	if opIdent {
		var inp *ast.CXArgument
		var out *ast.CXArgument

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0865.
		expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
		var expressionInputArg *ast.CXArgument
		if expressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0867.
			expressionInputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))
		} else {
			// panic("type is not cx argument deprecate\n\n")
			return
		}

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0868.
		expressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0])
		var expressionOutputArg *ast.CXArgument
		if expressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0870.
			expressionOutputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionOutputTypeSig.Meta))
		} else {
			// panic("type is not cx argument deprecate\n\n")
			return
		}

		inp = expressionInputArg.AssignmentElementGet(prgrm)
		out = expressionOutputArg.AssignmentElementGet(prgrm)

		if inp.SliceTyped() && out.SliceTyped() && len(inp.Indexes) == 0 && len(out.Indexes) == 0 {
			out.PassBy = opcodetable.PassByValue
		}
	}
	if expressionOperator != nil && !expressionOperator.BuiltIn() {
		// then it's a function call
		for _, inputIdx := range expression.InputsGet(prgrm) {
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0871.
			input := prgrm.CXTypeSignatureFromArrayGet(inputIdx)

			// Only a CXArgument slice needs its PassBy changed here.
			if input.Type != ast.TypeCXArgumentDeprecate {
				continue
			}
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0872.
			inp := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(input.Meta))

			assignElt := inp.AssignmentElementGet(prgrm)

			// we want to pass by value if we're sending the slice as a whole (no indexing)
			// unless it's a pointer to the slice
			if assignElt.SliceTyped() && len(assignElt.Indexes) == 0 && !declarationSpecifierFound(assignElt, opcodetable.DeclarationPointer) {
				assignElt.PassBy = opcodetable.PassByValue
			}
		}
	}
}

// lookupSymbol searches for `ident` in `symbols`, starting from the innermost scope.
func lookupSymbol(prgrm *ast.CXProgram, pkgName stringpool.StringGid, ident stringpool.StringGid, symbolTable *SymbolTable) (*ast.CXTypeSignature, error) {
	fullName := SymbolTableKey{SymbolTableKeyPackage: pkgName, SymbolTableKeyName: StripNameNumber(prgrm, ident)}
	for c := len(symbolTable.symbolsIndex) - 1; c >= 0; c-- {
		if symIdx, found := (symbolTable.symbolsIndex)[c][fullName]; found {
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S1776.
			return prgrm.CXTypeSignatureFromArrayGet(symbolTable.symbols[symIdx]), nil
		}
	}

	// Checking if `ident` refers to a function.
	pkg, err := prgrm.PackageGet(pkgName)
	if err != nil {
		return nil, err
	}

	notFound := fmt.Errorf("identifier '%s' does not exist", prgrm.CXProgramNameBytes(ident))
	// We're not checking for that error
	fn, err := pkg.FunctionGet(prgrm, ident)
	if err != nil {
		return nil, errors.New(err.Error() + ":" + notFound.Error() + fmt.Sprintf("--fullName=%s.%s", prgrm.CXProgramNameText(pkgName), prgrm.CXProgramNameText(fullName.SymbolTableKeyName)))
	}
	// Then we found a function by that name. Let's create a `cxcore.CXArgument` of
	// type `func` with that name.
	_, fnArg := ast.ArgumentMake(prgrm, ident, fn.FileName, fn.FileLine)
	fnArg.TypeSet(valuetypes.FUNC)
	fnArg.Package = ast.CXPackageIndex(pkg.Index)

	fnArgIdx := ast.CXArgumentIndex(fnArg.Index)
	_, fnArgTypeSig := prgrm.CXTypeSignatureAlloc()
	fnArgTypeSig.NameGid = fnArg.NameGid
	fnArgTypeSig.Offset = fnArg.Offset
	fnArgTypeSig.Package = fnArg.Package
	fnArgTypeSig.Type = ast.TypeCXArgumentDeprecate
	fnArgTypeSig.Meta = int(fnArgIdx)
	fnArgTypeSig.ArgDetails = fnArg.ArgDetails
	symbolTable.functionSymbols = append(symbolTable.functionSymbols, fnArgTypeSig.Index)

	return fnArgTypeSig, nil
}

// SymbolsTableUpdate adds `sym` to the innermost scope (last element of slice) in `symbols`.
func SymbolsTableUpdate(prgrm *ast.CXProgram, symbolTable *SymbolTable, typeSigIdx ast.CXTypeSignatureIndex, offset *valuetypes.Pointer, shouldAlreadyExist bool) {
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0876.
	typeSig := prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)

	var sym *ast.CXArgument
	if typeSig.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0878.
		sym = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta))
		if sym.Type == valuetypes.UNDEFINED && !TemporaryVariable(prgrm, typeSig.NameGid) {
			return
		}
	} else {
		// panic("type is not cx arg deprecate\n\n")
		// TODO: temporary return only
		sym = nil
	}

	if typeSig.NameGid != stringpool.StringGidNil {
		// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
		// Now an arena getter, site S0879.
		typeSigPkg, err := prgrm.PackageFromArrayGet(typeSig.Package)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}

		currFn, err := prgrm.CurrentFunctionGet()
		if err != nil {
			CompileErrorStatementAdd(prgrm, "error getting current function")
			return
		}

		if !currFn.LocalVariableDeclared(typeSig.NameGid) {
			GlobalSymbolGet(prgrm, symbolTable, typeSigPkg, typeSig.NameGid, typeSig.ArgDetails)
		}

		if len(symbolTable.symbolsIndex) == 0 {
			CompileErrorStatementAdd(prgrm, "a declaration outside every block")
			return
		}
		lastIdx := len(symbolTable.symbolsIndex) - 1
		fullName := SymbolTableKey{SymbolTableKeyPackage: typeSigPkg.NameGid, SymbolTableKeyName: StripNameNumber(prgrm, typeSig.NameGid)}

		// outerSym, err := lookupSymbol(sym.Package.Name, sym.Name, symbols)
		_, err = lookupSymbol(prgrm, typeSigPkg.NameGid, typeSig.NameGid, symbolTable)
		_, found := (symbolTable.symbolsIndex)[lastIdx][fullName]

		// then it wasn't found in any scope
		if err != nil && shouldAlreadyExist {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeIdentifierMissing, typeSig.ArgDetails, ast.CompileErrorOperands{int64(typeSig.NameGid)})
		}

		// then it was already added in the innermost scope
		if found {
			return
		}

		// then it is a new declaration
		if !shouldAlreadyExist && !found {
			// We remove it from local var array since it is already added to the symbols
			err := currFn.LocalVariableFromArrayRemove(typeSig.NameGid)
			if err != nil {
				CompileErrorStatementFailureAdd(prgrm, err)
				return
			}

			if !TemporaryVariable(prgrm, typeSig.NameGid) {
				scopeShadowCheck(prgrm, symbolTable, typeSigPkg, typeSig)
				// Change name to n:varname format
				typeSig.NameGid = prgrm.CxIrState.StringPool.StringPoolIntern(fmt.Appendf(nil, "%v:%s", symbolTable.varCount, prgrm.CXProgramNameBytes(typeSig.NameGid)))
				symbolTable.varCount++
			}

			symbolTable.symbols = append(symbolTable.symbols, typeSigIdx)
			// add name to symbols
			symbolTable.symbolsIndex[lastIdx][fullName] = len(symbolTable.symbols) - 1

			if symbolTable.escaped[fullName.SymbolTableKeyName] {
				escapeDeclare(prgrm, symbolTable, typeSig, sym, offset)
			} else if sym != nil {
				sym.NameGid = typeSig.NameGid
				sym.Offset = *offset
				updateSymbolsTableOffsetAdd(prgrm, typeSig, offset, ast.ArgSizeGet(prgrm, sym))
			} else {
				typeSig.Offset = *offset
				updateSymbolsTableOffsetAdd(prgrm, typeSig, offset, typeSig.SizeGet(prgrm, true))
			}
			gcRootsDeclare(prgrm, currFn, typeSig, sym)
		}
	}
}

// updateSymbolsTableOffsetAdd moves the frame offset past sizeBytes of
// typeSig, recording a frame that does not fit declarationSizeLimit.
func updateSymbolsTableOffsetAdd(prgrm *ast.CXProgram, typeSig *ast.CXTypeSignature, offset *valuetypes.Pointer, sizeBytes valuetypes.Pointer) {
	if !declarationSizeSumFits(*offset, sizeBytes) {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeDeclarationTooLarge, typeSig.ArgDetails, ast.CompileErrorOperands{int64(StripNameNumber(prgrm, typeSig.NameGid))})
	}
	*offset += sizeBytes
}

// MethodCallResolve resolves the method of a method call expression. The
// receiver is the first input and names the method as its last field. It
// returns false after recording why the method cannot be resolved.
func MethodCallResolve(prgrm *ast.CXProgram, expr *ast.CXExpression, symbolTable *SymbolTable) bool {
	if !expr.TypeMethodCall() {
		return true
	}
	expression := &prgrm.CXAtomicOps[expr.Index]
	receiverTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
	if receiverTypeSig.Type != ast.TypeCXArgumentDeprecate {
		CompileErrorStatementAdd(prgrm, "a method call on a value that is not a variable")
		return false
	}
	receiver := prgrm.CXArgGet(ast.CXArgumentIndex(receiverTypeSig.Meta))
	if len(receiver.Fields) == 0 {
		// f(x) for a variable f, not a method call (skycoin-cx#895).
		return functionValueCallResolve(prgrm, expression, receiver, symbolTable)
	}
	receiverPkg, err := prgrm.PackageFromArrayGet(receiver.Package)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return false
	}

	// The receiver may be a global, as box of box.Area().
	GlobalSymbolGet(prgrm, symbolTable, receiverPkg, receiver.NameGid, receiver.ArgDetails)
	symbolTypeSig, err := lookupSymbol(prgrm, receiverPkg.NameGid, receiver.NameGid, symbolTable)
	if err != nil {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeIdentifierMissing, receiver.ArgDetails, ast.CompileErrorOperands{int64(receiver.NameGid)})
		methodCallInvalidate(prgrm, expression)
		return false
	}

	strct := symbolTypeSig.StructTypeGet(prgrm)
	typeSig := symbolTypeSig
	receiverPointer := typeSignaturePointer(prgrm, symbolTypeSig)
	methodIdx := receiver.Fields[len(receiver.Fields)-1]
	// indirect is a receiver reached through a pointer, which is addressable.
	indirect := false
	for _, fieldIdx := range receiver.Fields[:len(receiver.Fields)-1] {
		if strct == nil {
			break
		}
		indirect = indirect || receiverPointer
		field, err := strct.FieldGet(prgrm, prgrm.CXArgFromArrayGet(fieldIdx).NameGid)
		if err != nil {
			break
		}
		typeSig = field
		strct = field.StructTypeGet(prgrm)
		receiverPointer = typeSignaturePointer(prgrm, field)
	}
	if strct == nil && typeSignatureInvalid(prgrm, typeSig) {
		// A value of no valid type has no methods, and its cause is the error.
		methodCallInvalidate(prgrm, expression)
		return false
	}
	if strct == nil {
		typeText := ast.FormattedTypeGet(prgrm, typeSig)
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodePrimitiveFieldAccess, receiver.ArgDetails, ast.CompileErrorOperands{int64(StripNameNumber(prgrm, symbolTypeSig.NameGid)), ast.CompileErrorOperandIntern(prgrm, typeText)})
		methodCallInvalidate(prgrm, expression)
		return false
	}

	strctPkg, err := prgrm.PackageFromArrayGet(strct.Package)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return false
	}
	method := prgrm.CXArgFromArrayGet(methodIdx)
	fnIdx, err := strctPkg.MethodGet(prgrm, strct.NameGid, method.NameGid)
	if err != nil {
		if field, fieldErr := strct.FieldGet(prgrm, method.NameGid); fieldErr == nil && field.Type == ast.TypeCXArgumentDeprecate && functionTypeElement(prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(field.Meta)), 0) {
			// p.f(x) for a field f of a function type (skycoin-cx#895).
			return functionValueCalleeSet(prgrm, expression, prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(field.Meta)), method.NameGid)
		}
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeMethodMissing, method.ArgDetails, ast.CompileErrorOperands{int64(strct.NameGid), int64(method.NameGid)})
		methodCallInvalidate(prgrm, expression)
		return false
	}
	expression = &prgrm.CXAtomicOps[expr.Index]
	expression.Callee = fnIdx
	receiver.Fields = receiver.Fields[:len(receiver.Fields)-1]
	methodInputs := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx).InputsGet(prgrm)
	methodPointer := len(methodInputs) > 0 && typeSignaturePointer(prgrm, prgrm.CXTypeSignatureFromArrayGet(methodInputs[0]))
	if !receiverPointer && methodPointer {
		if !indirect && receiver.PassBy != opcodetable.PassByReference && len(receiver.Indexes) == 0 && TemporaryVariable(prgrm, receiver.NameGid) {
			// A literal or a call result is not addressable
			// (https://go.dev/ref/spec#Calls).
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeMethodPointerValue, method.ArgDetails, ast.CompileErrorOperands{int64(method.NameGid), int64(strct.NameGid)})
		}
		receiver.PassBy = opcodetable.PassByReference
		receiverTypeSig.PassBy = opcodetable.PassByReference
	}
	if len(methodInputs) > 0 && !methodPointer {
		methodCallReceiverValue(prgrm, receiver, receiverTypeSig, receiverPointer)
	}

	return methodCallResultsType(prgrm, expression, strct, method)
}

// methodCallReceiverValue passes a pointer receiver to a value receiver as
// the value it points to, as Go does for p.m() and (&t).m().
func methodCallReceiverValue(prgrm *ast.CXProgram, receiver *ast.CXArgument, receiverTypeSig *ast.CXTypeSignature, receiverPointer bool) {
	elt := receiver.AssignmentElementGet(prgrm)
	specs := elt.DeclarationSpecifiers
	if receiver.PassBy == opcodetable.PassByReference && len(specs) > 0 && specs[len(specs)-1] == opcodetable.DeclarationPointer {
		receiver.PassBy = opcodetable.PassByValue
		receiverTypeSig.PassBy = opcodetable.PassByValue
		elt.DeclarationSpecifiers = specs[:len(specs)-1]
		return
	}
	if receiverPointer {
		elt.DereferenceOperations = append(elt.DereferenceOperations, opcodetable.DerefPointer)
		elt.DeclarationSpecifiers = append(elt.DeclarationSpecifiers, opcodetable.DeclarationDeref)
	}
}

// methodCallInvalidate types the result variables of a method call that
// cannot be resolved as types.INVALID, so their uses report nothing more.
func methodCallInvalidate(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator) {
	for _, resultIdx := range expression.OutputsGet(prgrm) {
		resultTypeSig := prgrm.CXTypeSignatureFromArrayGet(resultIdx)
		if resultTypeSig.Type != ast.TypeCXArgumentDeprecate || !bytes.HasPrefix(prgrm.CXProgramNameBytes(resultTypeSig.NameGid), []byte(opcodetable.MethodResultPrefix)) {
			continue
		}
		resultArgument := prgrm.CXArgGet(ast.CXArgumentIndex(resultTypeSig.Meta))
		if resultArgument.Type == valuetypes.UNDEFINED {
			resultArgument.Type, resultArgument.SizeBytes = valuetypes.INVALID, 0
		}
	}
}

// typeSignaturePointer reports whether typeSig is a pointer.
func typeSignaturePointer(prgrm *ast.CXProgram, typeSig *ast.CXTypeSignature) bool {
	switch typeSig.Type {
	case ast.TypeCXArgumentDeprecate:
		return prgrm.CXArgGet(ast.CXArgumentIndex(typeSig.Meta)).PointerTyped()
	case ast.TypePointerStruct, ast.TypePointerAtomic, ast.TypePointerArrayAtomic, ast.TypePointerSliceAtomic:
		return true
	}
	return false
}

// methodCallResultsType gives the result variables of MethodCallValue the
// types of the outputs of the method. It returns false after recording a
// method without the outputs its call uses.
func methodCallResultsType(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator, strct *ast.CXStruct, method *ast.CXArgument) bool {
	if !callResultsType(prgrm, expression) {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeMethodResultMissing, method.ArgDetails, ast.CompileErrorOperands{int64(strct.NameGid), int64(method.NameGid)})
		methodCallInvalidate(prgrm, expression)
		return false
	}
	return true
}

// callResultsType gives the result variables of MethodCallValue the types of
// the outputs of the callee of expression, a method or a function value. It
// returns false when the call uses an output the callee does not have.
func callResultsType(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator) bool {
	calleeOutputs := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee).OutputsGet(prgrm)
	for i, resultIdx := range expression.OutputsGet(prgrm) {
		resultTypeSig := prgrm.CXTypeSignatureFromArrayGet(resultIdx)
		if resultTypeSig.Type != ast.TypeCXArgumentDeprecate || !bytes.HasPrefix(prgrm.CXProgramNameBytes(resultTypeSig.NameGid), []byte(opcodetable.MethodResultPrefix)) {
			continue
		}
		resultArgument := prgrm.CXArgGet(ast.CXArgumentIndex(resultTypeSig.Meta))
		if resultArgument.Type != valuetypes.UNDEFINED {
			continue
		}
		if i >= len(calleeOutputs) {
			return false
		}

		outputTypeSig := prgrm.CXTypeSignatureFromArrayGet(calleeOutputs[i])
		if outputTypeSig.Type != ast.TypeCXArgumentDeprecate {
			resultName, pkg, details := resultTypeSig.NameGid, resultTypeSig.Package, resultTypeSig.ArgDetails
			index := resultTypeSig.Index
			*resultTypeSig = *outputTypeSig
			resultTypeSig.Index, resultTypeSig.NameGid, resultTypeSig.Package, resultTypeSig.ArgDetails = index, resultName, pkg, details
			continue
		}

		output := prgrm.CXArgGet(ast.CXArgumentIndex(outputTypeSig.Meta))
		resultArgument.TypeSet(output.Type)
		resultArgument.DeclarationSpecifiers = output.DeclarationSpecifiers
		resultArgument.Lengths = output.Lengths
		resultArgument.StructType = output.StructType
		resultArgument.SizeBytes = output.SizeBytes
		if output.StructType != nil {
			resultArgument.SizeBytes = output.StructType.StructSizeGet(prgrm)
		}
		resultArgument.PointerTargetType = output.PointerTargetType
		resultArgument.PassBy = output.PassBy
		resultArgument.Inputs, resultArgument.Outputs = output.Inputs, output.Outputs
	}
	return true
}

// GiveOffset
func GiveOffset(prgrm *ast.CXProgram, symbolTable *SymbolTable, typeSigIdx ast.CXTypeSignatureIndex) {
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0925.
	symTypeSig := prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)
	symTypeSigName := StripNameNumber(prgrm, symTypeSig.NameGid)
	if symTypeSigName != stringpool.StringGidNil {
		// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
		// Now an arena getter, site S0926.
		symPkg, err := prgrm.PackageFromArrayGet(symTypeSig.Package)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}

		currFn, err := prgrm.CurrentFunctionGet()
		if err != nil {
			// TODO: improve error handling
			CompileErrorStatementAdd(prgrm, "error getting current function")
			return
		}

		if !currFn.LocalVariableDeclared(symTypeSigName) {
			GlobalSymbolGet(prgrm, symbolTable, symPkg, symTypeSigName, symTypeSig.ArgDetails)
		}

		argTypeSignature, err := lookupSymbol(prgrm, symPkg.NameGid, symTypeSigName, symbolTable)
		if err == nil && dereferenceNonPointer(prgrm, symTypeSig, argTypeSignature) {
			return
		}
		if err == nil {
			SymbolFieldsCopy(prgrm, symTypeSig, argTypeSignature)
			ArgFieldsCopy(prgrm, symTypeSig, argTypeSignature)
		}
	}
}

// TemporaryVariableComplete completes the temp variable expression.
func TemporaryVariableComplete(prgrm *ast.CXProgram, expr *ast.CXExpression) {
	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0927.
	expression, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	expressionOperatorInputs := expressionOperator.InputsGet(prgrm)
	expressionOperatorOutputs := expressionOperator.OutputsGet(prgrm)

	opIdentFn := ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity)
	opIdent := false
	if expressionOperator != nil && expressionOperator.Opcode == opIdentFn.Opcode && len(expressionOperatorInputs) == len(opIdentFn.Inputs) && len(expressionOperatorOutputs) == len(opIdentFn.Outputs) {
		opIdent = true
	}

	if expressionOperator != nil && (opIdent || ast.OpcodeOperatorArithmetic(expressionOperator.Opcode)) && len(expression.OutputsGet(prgrm)) > 0 && len(expression.InputsGet(prgrm)) > 0 {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0929.
		outputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.OutputsGet(prgrm)[0])
		// An element of a literal of pointers or mixed dimensions, tmp[i], has
		// its type from the literal.
		if TemporaryVariable(prgrm, outputTypeSig.NameGid) && !argumentIndexedElement(prgrm, outputTypeSig) {
			if outputTypeSig.Type == ast.TypeCXArgumentDeprecate {
				outputArgIdx := ast.CXArgumentIndex(outputTypeSig.Meta)

				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0930.
				expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
				if expressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S0931.
					expressionInputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))

					// x.f is sized by its field, not by the element of x.
					expressionInput := expressionInputArg.AssignmentElementGet(prgrm)
					// then it's a temporary variable and it needs to adopt its input's type
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1728.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).Type = expressionInput.Type
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1729.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).PointerTargetType = expressionInput.PointerTargetType
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1730.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).SizeBytes = expressionInput.SizeBytes
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1731.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).PreviouslyDeclared = true
				} else if expressionInputTypeSig.Type == ast.TypeAtomic {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1732.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).Type = expressionInputTypeSig.TypeGet(prgrm)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1733.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).SizeBytes = valuetypes.Code(expressionInputTypeSig.Meta).Size()
				} else if expressionInputTypeSig.Type == ast.TypePointerAtomic {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1734.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).Type = expressionInputTypeSig.TypeGet(prgrm)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1735.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).SizeBytes = valuetypes.Code(expressionInputTypeSig.Meta).Size()
				} else if expressionInputTypeSig.Type == ast.TypeArrayAtomic || expressionInputTypeSig.Type == ast.TypeSliceAtomic || expressionInputTypeSig.Type == ast.TypePointerArrayAtomic || expressionInputTypeSig.Type == ast.TypePointerSliceAtomic {
					// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
					// Now an arena getter, site S0932.
					arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(expressionInputTypeSig.Meta)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1736.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).Type = expressionInputTypeSig.TypeGet(prgrm)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1737.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).SizeBytes = valuetypes.Code(arrDetails.Meta).Size()
				} else if expressionInputTypeSig.Type == ast.TypeStruct || expressionInputTypeSig.Type == ast.TypePointerStruct {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1738.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).Type = expressionInputTypeSig.TypeGet(prgrm)
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1739.
					prgrm.CXArgGet(ast.CXArgumentIndex(outputArgIdx)).SizeBytes = expressionInputTypeSig.SizeGet(prgrm, false)
				} else {
					CompileErrorStatementAdd(prgrm, "type is not known")
					return
				}

			} else if outputTypeSig.Type == ast.TypeAtomic || outputTypeSig.Type == ast.TypePointerAtomic {
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0933.
				expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
				if expressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S0934.
					expressionInputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))
					outputTypeSig.Meta = int(expressionInputArg.Type)
				} else if expressionInputTypeSig.Type == ast.TypeAtomic {
					outputTypeSig.Meta = expressionInputTypeSig.Meta
				} else if expressionInputTypeSig.Type == ast.TypePointerAtomic {
					outputTypeSig.Meta = expressionInputTypeSig.Meta
				} else if expressionInputTypeSig.Type == ast.TypeSliceAtomic || expressionInputTypeSig.Type == ast.TypeArrayAtomic || expressionInputTypeSig.Type == ast.TypePointerArrayAtomic || expressionInputTypeSig.Type == ast.TypePointerSliceAtomic {
					// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
					// Now an arena getter, site S0935.
					sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(expressionInputTypeSig.Meta)
					outputTypeSig.Meta = sliceDetails.Meta
				} else if expressionInputTypeSig.Type == ast.TypeStruct || expressionInputTypeSig.Type == ast.TypePointerStruct {
					// A field, the operand of && or || in list.items[i].open.
					outputTypeSig.Meta = int(expressionInputTypeSig.TypeGet(prgrm))
				} else {
					CompileErrorStatementAdd(prgrm, "type is not known")
					return
				}
			} else if outputTypeSig.Type == ast.TypeArrayAtomic {
				// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
				// Now an arena getter, site S0936.
				outputArrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(outputTypeSig.Meta)
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0937.
				expressionInputTypeSig := prgrm.CXTypeSignatureFromArrayGet(expression.InputsGet(prgrm)[0])
				if expressionInputTypeSig.Type == ast.TypeCXArgumentDeprecate {
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S0938.
					expressionInputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(expressionInputTypeSig.Meta))
					outputArrDetails.Meta = int(expressionInputArg.Type)
				} else if expressionInputTypeSig.Type == ast.TypeAtomic {
					outputArrDetails.Meta = expressionInputTypeSig.Meta
				} else if expressionInputTypeSig.Type == ast.TypePointerAtomic {
					outputArrDetails.Meta = expressionInputTypeSig.Meta
				} else if expressionInputTypeSig.Type == ast.TypeArrayAtomic {
					// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
					// Now an arena getter, site S0939.
					arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(expressionInputTypeSig.Meta)
					outputArrDetails.Meta = arrDetails.Meta
				} else {
					CompileErrorStatementAdd(prgrm, "type is not known")
					return
				}
			} else if outputTypeSig.Type != ast.TypeSliceAtomic {
				// The value of a slice literal is typed already.
				CompileErrorStatementAdd(prgrm, "type is not known")
				return
			}
		}
	}
}

// ArgFieldsCopy copies 'arg' fields to 'sym' fields.
// copyArgFieldsIndexesCheck records indexes past the dimensions of the type
// and drops them, so later passes never index past its lengths.
func copyArgFieldsIndexesCheck(prgrm *ast.CXProgram, sym *ast.CXArgument, typeSig *ast.CXTypeSignature) {
	dimensions := 0
	switch typeSig.Type {
	case ast.TypeAtomic:
	case ast.TypeArrayAtomic, ast.TypePointerArrayAtomic, ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		dimensions = len(prgrm.CXTypeSignatureArrayFromArrayGet(typeSig.Meta).Lengths)
	default:
		return
	}
	if len(sym.Indexes) <= dimensions {
		return
	}
	prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndexing, sym.ArgDetails, ast.CompileErrorOperands{})
	sym.Indexes = sym.Indexes[:dimensions]
}

func ArgFieldsCopy(prgrm *ast.CXProgram, symTypeSignature, argTypeSignature *ast.CXTypeSignature) {
	var sym *ast.CXArgument
	if symTypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0941.
		sym = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(symTypeSignature.Meta))
	} else {
		sym = nil
	}

	var arg *ast.CXArgument
	if argTypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0943.
		arg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(argTypeSignature.Meta))
	} else {
		arg = nil
	}

	if sym != nil && arg == nil {
		copyArgFieldsIndexesCheck(prgrm, sym, argTypeSignature)
	}

	// TODO: check if this needs a change
	if sym == nil && arg == nil {
		if !(symTypeSignature.Type == ast.TypeSliceAtomic && argTypeSignature.Type == ast.TypeSliceAtomic) && !(symTypeSignature.Type == ast.TypeStruct && argTypeSignature.Type == ast.TypeStruct) && !(symTypeSignature.Type == ast.TypePointerStruct && argTypeSignature.Type == ast.TypePointerStruct) {
			// Only copy meta if sym and arg are not type slice atomic.
			symTypeSignature.Meta = argTypeSignature.Meta
		}

		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Offset = argTypeSignature.Offset

		return
	} else if sym != nil && ast.CXArgumentTypePointerAtomic(sym) && argTypeSignature.Type == ast.TypePointerAtomic {
		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Meta = argTypeSignature.Meta
		symTypeSignature.Offset = argTypeSignature.Offset

		return

	} else if sym != nil && arg == nil && argTypeSignature.Type == ast.TypePointerAtomic {
		sym.NameGid = argTypeSignature.NameGid
		sym.Package = argTypeSignature.Package
		sym.Type = valuetypes.Code(argTypeSignature.Meta)

		sym.Offset = argTypeSignature.Offset

		declSpec := []int{opcodetable.DeclarationBasic, opcodetable.DeclarationPointer}
		for _, spec := range sym.DeclarationSpecifiers {
			// checking if we need to remove or add cxcore.DECL_POINTERs
			// also we could be removing
			switch spec {
			case opcodetable.DeclarationIndexing:
				prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndexing, sym.ArgDetails, ast.CompileErrorOperands{})
			case opcodetable.DeclarationDeref:
				if declSpec[len(declSpec)-1] == opcodetable.DeclarationPointer {
					declSpec = declSpec[:len(declSpec)-1]
				} else {
					prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndirection, sym.ArgDetails, ast.CompileErrorOperands{})
				}
			case opcodetable.DeclarationPointer:
				// &p on a *T p is a **T.
				if sym.PassBy == opcodetable.PassByReference {
					declSpec = append(declSpec, opcodetable.DeclarationPointer)
				}
			}
		}
		sym.DeclarationSpecifiers = declSpec

		return
	} else if sym != nil && arg == nil && (len(sym.DeclarationSpecifiers) > 0 || len(sym.DereferenceOperations) > 0) && argTypeSignature.Type == ast.TypeArrayAtomic {
		arrayGid := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayAlloc()
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0944.
		arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(argTypeSignature.Meta)
		newArrDetails := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(arrayGid)
		newArrDetails.Meta = arrDetails.Meta
		newArrDetails.Lengths = arrDetails.Lengths
		newArrDetails.Indexes = sym.Indexes
		newArrDetailsIdx := int(objmodel.GidIndex(int64(arrayGid)))

		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Meta = newArrDetailsIdx
		symTypeSignature.Offset = argTypeSignature.Offset
		symTypeSignature.PassBy = sym.PassBy

		return
	} else if sym != nil && arg == nil && (len(sym.DeclarationSpecifiers) > 0 || len(sym.DereferenceOperations) > 0) && argTypeSignature.Type == ast.TypePointerArrayAtomic {
		arrayGid := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayAlloc()
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0947.
		arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(argTypeSignature.Meta)
		newArrDetails := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(arrayGid)
		newArrDetails.Meta = arrDetails.Meta
		newArrDetails.Lengths = arrDetails.Lengths
		newArrDetails.Indexes = sym.Indexes
		newArrDetailsIdx := int(objmodel.GidIndex(int64(arrayGid)))

		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Meta = newArrDetailsIdx
		symTypeSignature.Offset = argTypeSignature.Offset
		symTypeSignature.PassBy = sym.PassBy

		for _, decl := range sym.DeclarationSpecifiers {
			// parr[i] indexes *parr, as in Go.
			if decl == opcodetable.DeclarationDeref || decl == opcodetable.DeclarationIndexing {
				symTypeSignature.Deref = true
			}
		}

		return
	} else if sym != nil && arg == nil && argTypeSignature.Type == ast.TypeSliceAtomic {
		arrayGid := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayAlloc()
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0950.
		arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(argTypeSignature.Meta)
		newArrDetails := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(arrayGid)
		newArrDetails.Meta = arrDetails.Meta
		newArrDetails.Lengths = arrDetails.Lengths
		newArrDetails.Indexes = sym.Indexes
		newArrDetailsIdx := int(objmodel.GidIndex(int64(arrayGid)))

		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Meta = newArrDetailsIdx
		symTypeSignature.Offset = argTypeSignature.Offset
		symTypeSignature.PassBy = sym.PassBy

		for _, decl := range sym.DeclarationSpecifiers {
			switch decl {
			case opcodetable.DeclarationDeref, opcodetable.DerefSlice, opcodetable.DerefArray:
				symTypeSignature.Deref = true
			}
		}

		for _, deref := range sym.DereferenceOperations {
			switch deref {
			case opcodetable.DerefSlice:
				symTypeSignature.Deref = true
			}
		}

		return
	} else if sym != nil && arg == nil && argTypeSignature.Type == ast.TypePointerSliceAtomic {
		if len(sym.Indexes) > 0 && pointerIndexedBeforeDeref(sym.DeclarationSpecifiers) {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndexing, sym.ArgDetails, ast.CompileErrorOperands{})
		}
		arrayGid := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayAlloc()
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0953.
		arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(argTypeSignature.Meta)
		newArrDetails := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(arrayGid)
		newArrDetails.Meta = arrDetails.Meta
		newArrDetails.Lengths = arrDetails.Lengths
		newArrDetails.Indexes = sym.Indexes
		newArrDetailsIdx := int(objmodel.GidIndex(int64(arrayGid)))

		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Meta = newArrDetailsIdx
		symTypeSignature.Offset = argTypeSignature.Offset
		symTypeSignature.PassBy = sym.PassBy

		for _, decl := range sym.DeclarationSpecifiers {
			switch decl {
			case opcodetable.DeclarationDeref, opcodetable.DerefSlice, opcodetable.DerefArray:
				symTypeSignature.Deref = true
			}
		}

		for _, deref := range sym.DereferenceOperations {
			switch deref {
			case opcodetable.DerefSlice:
				symTypeSignature.Deref = true
			}
		}

		return
	} else if sym != nil && arg == nil && argTypeSignature.Type == ast.TypeStruct || argTypeSignature.Type == ast.TypePointerStruct {
		structGid := prgrm.CxIrState.CXTypeSignatureStructMng.CXTypeSignatureStructAlloc()
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S0956.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(argTypeSignature.Meta)
		newStructDetails := prgrm.CxIrState.CXTypeSignatureStructMng.CXTypeSignatureStructGet(structGid)
		newStructDetails.StructType = structDetails.StructType
		newStructDetails.Fields = sym.Fields
		newStructDetailsIdx := int(objmodel.GidIndex(int64(structGid)))

		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Meta = newStructDetailsIdx
		symTypeSignature.Offset = argTypeSignature.Offset
		symTypeSignature.PassBy = sym.PassBy

		if argTypeSignature.Type == ast.TypePointerStruct && len(sym.Fields) == 0 {
			for _, decl := range sym.DeclarationSpecifiers {
				if decl == opcodetable.DeclarationDeref {
					symTypeSignature.Deref = true
				}
			}
		}

		if len(sym.Fields) > 0 {
			elt := sym.AssignmentElementGet(prgrm)

			declSpec := []int{}
			for c := 0; c < len(elt.DeclarationSpecifiers); c++ {
				switch elt.DeclarationSpecifiers[c] {
				case opcodetable.DeclarationIndexing:
					if declSpec[len(declSpec)-1] == opcodetable.DeclarationArray || declSpec[len(declSpec)-1] == opcodetable.DeclarationSlice {
						declSpec = declSpec[:len(declSpec)-1]
					} else {
						prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndexing, sym.ArgDetails, ast.CompileErrorOperands{})
					}
				case opcodetable.DeclarationDeref:
					if declSpec[len(declSpec)-1] == opcodetable.DeclarationPointer {
						declSpec = declSpec[:len(declSpec)-1]
					} else {
						prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndirection, sym.ArgDetails, ast.CompileErrorOperands{})
					}
				default:
					declSpec = append(declSpec, elt.DeclarationSpecifiers[c])
				}
			}

			elt.DeclarationSpecifiers = declSpec
		}

		return
	} else if sym != nil && arg == nil && (len(sym.DeclarationSpecifiers) > 1 || len(sym.DereferenceOperations) > 1) {
		sym.NameGid = argTypeSignature.NameGid
		sym.Package = argTypeSignature.Package
		sym.Type = valuetypes.Code(argTypeSignature.Meta)
		sym.Offset = argTypeSignature.Offset

		return
	} else if sym != nil && arg == nil {
		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Meta = argTypeSignature.Meta
		symTypeSignature.Offset = argTypeSignature.Offset
		return
	} else if sym == nil && arg != nil {
		symTypeSignature.NameGid = argTypeSignature.NameGid
		symTypeSignature.Package = argTypeSignature.Package
		symTypeSignature.Type = argTypeSignature.Type
		symTypeSignature.Meta = argTypeSignature.Meta
		symTypeSignature.Offset = argTypeSignature.Offset

		return
	}

	// This is for test-pointers when CXArgumentTypeAtomic includes types.IDENTIFIER
	// else if sym == nil && arg != nil && symTypeSignature.PassBy != 0 && arg.Type.Primitive() {
	// 	symTypeSignature.Meta = int(arg.Type)
	// 	symTypeSignature.Offset = arg.Offset

	// 	return
	// }

	sym.NameGid = arg.NameGid
	sym.Offset = arg.Offset
	sym.Type = arg.Type

	// The parameter itself is processed too, at the site of its declaration.
	use := !copyArgFieldsDeclarationSite(prgrm, sym, arg)
	if use {
		// FIXME Maybe we can unify this later.
		if len(sym.Fields) > 0 {
			indexedFieldBaseDeref(sym, arg)
			fieldPointerDeref(sym, arg)
			elt := sym.AssignmentElementGet(prgrm)

			declSpec := []int{}
			for c := 0; c < len(elt.DeclarationSpecifiers); c++ {
				switch elt.DeclarationSpecifiers[c] {
				case opcodetable.DeclarationIndexing:
					if declSpec[len(declSpec)-1] == opcodetable.DeclarationArray || declSpec[len(declSpec)-1] == opcodetable.DeclarationSlice {
						declSpec = declSpec[:len(declSpec)-1]
					} else {
						prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndexing, sym.ArgDetails, ast.CompileErrorOperands{})
					}
				case opcodetable.DeclarationDeref:
					if declSpec[len(declSpec)-1] == opcodetable.DeclarationPointer {
						declSpec = declSpec[:len(declSpec)-1]
					} else {
						prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndirection, sym.ArgDetails, ast.CompileErrorOperands{})
					}
				default:
					declSpec = append(declSpec, elt.DeclarationSpecifiers[c])
				}
			}

			elt.DeclarationSpecifiers = declSpec
		} else {
			pointerArrayIndexed := pointerArrayIndexDeref(sym, arg)
			declSpec := make([]int, len(arg.DeclarationSpecifiers))

			for i, spec := range arg.DeclarationSpecifiers {
				declSpec[i] = spec
			}

			for _, spec := range sym.DeclarationSpecifiers {
				// checking if we need to remove or add cxcore.DECL_POINTERs
				// also we could be removing
				switch spec {
				case opcodetable.DeclarationIndexing:
					if pointerArrayIndexed {
						// parr[i] indexes *parr, as in Go.
						declSpec = declSpec[:len(declSpec)-2]
						pointerArrayIndexed = false
					} else if len(declSpec) > 0 && (declSpec[len(declSpec)-1] == opcodetable.DeclarationArray || declSpec[len(declSpec)-1] == opcodetable.DeclarationSlice) {
						declSpec = declSpec[:len(declSpec)-1]
					} else {
						prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndexing, sym.ArgDetails, ast.CompileErrorOperands{})
					}
				case opcodetable.DeclarationDeref:
					if declSpec[len(declSpec)-1] == opcodetable.DeclarationPointer {
						declSpec = declSpec[:len(declSpec)-1]
					} else {
						prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeInvalidIndirection, sym.ArgDetails, ast.CompileErrorOperands{})
					}
				case opcodetable.DeclarationPointer:
					if use {
						// This function is also called so it assigns offset and other fields to signature parameters
						//
						declSpec = append(declSpec, opcodetable.DeclarationPointer)
					}
				}
			}

			sym.DeclarationSpecifiers = declSpec
		}
	} else if sym.PassBy == opcodetable.PassByReference && len(sym.Fields) == 0 && len(sym.DeclarationSpecifiers) == 1 && sym.DeclarationSpecifiers[0] == opcodetable.DeclarationPointer {
		// &T{...} takes the address of a temporary declared on its own line.
		sym.DeclarationSpecifiers = append(append([]int{}, arg.DeclarationSpecifiers...), opcodetable.DeclarationPointer)
	} else {
		sym.DeclarationSpecifiers = arg.DeclarationSpecifiers
	}

	sym.StructType = arg.StructType

	// FIXME: In other processes like SymbolFieldsCopy the symbol is assigned with lengths.
	// If we already have some lengths, we skip this. This needs to be fixed in the redesign of the cxgo.
	if len(sym.Lengths) == 0 {
		sym.Lengths = arg.Lengths
	}

	// sym.Lengths = arg.Lengths
	sym.Package = arg.Package
	sym.SizeBytes = arg.SizeBytes
	elementStruct := pointerArrayElementStruct(sym, arg)
	if elementStruct {
		// (*parr)[i] is a T, while parr has the size of a pointer.
		sym.SizeBytes = arg.StructType.StructSizeGet(prgrm)
	}

	// Checking if it's a slice struct field. We'll do the same process as
	// below (as in the `arg.SliceTyped` check), but the process differs in the
	// case of a slice struct field.
	assignElement := sym.AssignmentElementGet(prgrm)
	if (!arg.SliceTyped() || derefOpFound(sym, opcodetable.DerefArray)) && arg.StructType != nil && assignElement.SliceTyped() && assignElement.ArraySliceDimensions() == 0 && assignElement != sym {
		for i, deref := range assignElement.DereferenceOperations {
			// The cxgo when reading `foo[5]` in postfix-expression.go does not know if `foo`
			// is a slice or an array. At this point we now know it's a slice and we need
			// to change those dereferences to cxcore.DerefSlice.
			if deref == opcodetable.DerefArray {
				assignElement.DereferenceOperations[i] = opcodetable.DerefSlice
			}
		}

		if len(assignElement.DereferenceOperations) > 0 && assignElement.DereferenceOperations[0] == opcodetable.DerefPointer {
			assignElement.DereferenceOperations = assignElement.DereferenceOperations[1:]
		}
	}

	if arg.ArraySliceMixed() && (derefOpFound(sym, opcodetable.DerefArray) || derefOpFound(sym, opcodetable.DerefSlice)) {
		indexDerefsOfLengths(sym, arg.Lengths)
	} else if arg.SliceTyped() {
		if !derefOpFound(sym, opcodetable.DerefArray) {
			// Then we're handling the slice itself, and we need to dereference it.
			sym.DereferenceOperations = append([]int{opcodetable.DerefPointer}, sym.DereferenceOperations...)
		} else {
			for i, deref := range sym.DereferenceOperations {
				// The cxgo when reading `foo[5]` in postfix-expression.go does not know if `foo`
				// is a slice or an array. At this point we now know it's a slice and we need
				// to change those dereferences to cxcore.DerefSlice.
				if deref == opcodetable.DerefArray {
					sym.DereferenceOperations[i] = opcodetable.DerefSlice
				}
			}
		}
	}

	if len(sym.Fields) > 0 {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0959.
		symField := prgrm.CXArgFromArrayGet(sym.Fields[len(sym.Fields)-1])
		if sym.Type == valuetypes.POINTER && arg.StructType != nil {
			sym.PointerTargetType = symField.Type
		} else {
			sym.Type = symField.Type
			sym.PointerTargetType = symField.PointerTargetType
			sym.Inputs, sym.Outputs = symField.Inputs, symField.Outputs
		}
	} else if elementStruct {
		sym.Type = arg.PointerTargetType
		sym.PointerTargetType = valuetypes.UNUSED
	} else {
		sym.Type = arg.Type
		sym.PointerTargetType = arg.PointerTargetType
		// The signature of a function type, skycoin-cx#895.
		sym.Inputs, sym.Outputs = arg.Inputs, arg.Outputs
	}
}

// SymbolFieldsCopy copies the correct field values for the sym.Fields from their struct fields.
func SymbolFieldsCopy(prgrm *ast.CXProgram, symTypeSignature, argTypeSignature *ast.CXTypeSignature) {
	if typeSignatureInvalid(prgrm, argTypeSignature) {
		// The fields of a value of no valid type have no type either, so their
		// uses report nothing more.
		if symTypeSignature.Type == ast.TypeCXArgumentDeprecate {
			for _, fieldIdx := range prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(symTypeSignature.Meta)).Fields {
				prgrm.CXArgFromArrayGet(fieldIdx).Type = valuetypes.INVALID
			}
		}
		return
	}
	var argStructType *ast.CXStruct
	if argTypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0960.
		arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(argTypeSignature.Meta))
		argStructType = arg.StructType
	} else if argTypeSignature.Type == ast.TypeStruct {
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S0961.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(argTypeSignature.Meta)
		argStructType = structDetails.StructType
	} else if argTypeSignature.Type == ast.TypePointerStruct {
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S0962.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(argTypeSignature.Meta)
		argStructType = structDetails.StructType
	} else {
		symbolFieldAccessPrimitiveCheck(prgrm, symTypeSignature, argTypeSignature)
		return
	}

	// nil for a struct signature.
	var sym *ast.CXArgument
	var symFields []ast.CXArgumentIndex
	if symTypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0964.
		sym = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(symTypeSignature.Meta))
		symFields = sym.Fields
	} else if symTypeSignature.Type == ast.TypeStruct {
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S0965.
		symStructDetails := prgrm.CXTypeSignatureStructFromArrayGet(symTypeSignature.Meta)
		symFields = symStructDetails.Fields
	} else if symTypeSignature.Type == ast.TypePointerStruct {
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S0966.
		symStructDetails := prgrm.CXTypeSignatureStructFromArrayGet(symTypeSignature.Meta)
		symFields = symStructDetails.Fields
	} else {
		// panic("type is type cxargument deprecate\n\n")
		// SymbolFieldsCopy is only needed for struct types
		// So we return from here
		return
	}

	if len(symFields) > 0 {
		if argStructType == nil || len(argStructType.Fields) == 0 {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeNoFields, symTypeSignature.ArgDetails, ast.CompileErrorOperands{int64(symTypeSignature.NameGid)})
			return
		}

		// checking if fields do exist in their StructType
		// and assigning that StructType to the sym.Field
		strct := argStructType
		// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
		// Now an arena getter, site S0967.
		strctPkg, err := prgrm.PackageFromArrayGet(strct.Package)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}

		for fieldIndex, fldIdx := range symFields {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0968.
			field := prgrm.CXArgFromArrayGet(fldIdx)
			if inFld, err := strct.FieldGet(prgrm, field.NameGid); err == nil {
				if inFld.StructTypeGet(prgrm) != nil {
					field.StructType = strct
					strct = inFld.StructTypeGet(prgrm)
				} else if fieldIndex < len(symFields)-1 {
					symbolFieldsAfterNonStruct(prgrm, field, inFld, symFields[fieldIndex+1:])
					return
				}
			} else {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S0969.
				methodName := prgrm.CXArgFromArrayGet(symFields[len(symFields)-1]).NameGid
				receiverType := strct.NameGid

				if methodIdx, methodErr := strctPkg.MethodGet(prgrm, receiverType, methodName); methodErr == nil {
					method := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(methodIdx)
					methodOutputs := method.OutputsGet(prgrm)
					// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
					// Now an arena getter, site S0971.
					methodOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(methodOutputs[0])

					var methodOutputArg *ast.CXArgument
					if methodOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
						// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
						// Now an arena getter, site S0973.
						methodOutputArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(methodOutputTypeSig.Meta))

						field.Type = methodOutputArg.Type
						field.PointerTargetType = methodOutputArg.PointerTargetType
					} else {
						field.Type = methodOutputTypeSig.TypeGet(prgrm)
					}
				} else {
					prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeText, field.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, err.Error())})
					// The field has no type, so its uses report nothing more.
					field.Type = valuetypes.INVALID
				}
			}
		}

		strct = argStructType
		// then we copy all the type struct fields
		// to the respective symFields
		for _, nameFldIdx := range symFields {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0974.
			nameField := prgrm.CXArgFromArrayGet(nameFldIdx)
			if nameField.StructType != nil {
				strct = nameField.StructType
			}

			for _, typeSignatureIdx := range strct.Fields {
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0975.
				typeSignature := prgrm.CXTypeSignatureFromArrayGet(typeSignatureIdx)

				if typeSignature.Type == ast.TypeCXArgumentDeprecate {
					fieldIdx := typeSignature.Meta
					// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
					// Now an arena getter, site S1740.
					field := prgrm.CXArgGet(ast.CXArgumentIndex(fieldIdx))

					if nameField.NameGid == field.NameGid {
						symbolFieldTypeSet(nameField, field, sym)
						if field.StructType != nil {
							strct = field.StructType
						}
						break
					}
				} else if field, ok := typeSignatureArgument(prgrm, typeSignature); ok && nameField.NameGid == typeSignature.NameGid && symbolFieldCompound(typeSignature, &field) {
					// A field of a pointer to an array or slice, or of an array of
					// arrays, has no case of its own below.
					field.PassBy = typeSignature.PassBy
					symbolFieldTypeSet(nameField, &field, sym)
					break
				} else if nameField.NameGid == typeSignature.NameGid && typeSignature.Type == ast.TypeAtomic {
					nameField.Type = valuetypes.Code(typeSignature.Meta)
					nameField.StructType = nil
					nameField.SizeBytes = typeSignature.SizeGet(prgrm, false)

					// TODO: this should not be needed.
					if len(nameField.DeclarationSpecifiers) > 0 {
						nameField.DeclarationSpecifiers = append([]int{opcodetable.DeclarationBasic}, nameField.DeclarationSpecifiers[1:]...)
					} else {
						nameField.DeclarationSpecifiers = []int{opcodetable.DeclarationBasic}
					}

					break
				} else if nameField.NameGid == typeSignature.NameGid && typeSignature.Type == ast.TypePointerAtomic {
					nameField.Type = valuetypes.Code(typeSignature.Meta)
					nameField.StructType = nil
					nameField.SizeBytes = valuetypes.PointerSizeBytes
					specs := []int{opcodetable.DeclarationBasic, opcodetable.DeclarationPointer}
					if len(nameField.DeclarationSpecifiers) > 0 {
						specs = append(specs, nameField.DeclarationSpecifiers[1:]...)
					}
					nameField.DeclarationSpecifiers = specs

					break
				} else if nameField.NameGid == typeSignature.NameGid && typeSignature.Type == ast.TypeArrayAtomic {
					// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
					// Now an arena getter, site S0976.
					typeSignatureArray := prgrm.CXTypeSignatureArrayFromArrayGet(typeSignature.Meta)
					nameField.Type = valuetypes.Code(typeSignatureArray.Meta)
					nameField.StructType = nil
					nameField.SizeBytes = valuetypes.Code(typeSignatureArray.Meta).Size()
					nameField.Lengths = typeSignatureArray.Lengths
					if sym != nil {
						sym.Lengths = typeSignatureArray.Lengths
					}

					// TODO: this should not be needed.
					if len(nameField.DeclarationSpecifiers) > 0 {
						nameField.DeclarationSpecifiers = append([]int{opcodetable.DeclarationBasic, opcodetable.DeclarationArray}, nameField.DeclarationSpecifiers[1:]...)
					} else {
						nameField.DeclarationSpecifiers = []int{opcodetable.DeclarationBasic}
					}
					break
				} else if nameField.NameGid == typeSignature.NameGid && typeSignature.Type == ast.TypeSliceAtomic {
					// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
					// Now an arena getter, site S0977.
					sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(typeSignature.Meta)
					nameField.Type = valuetypes.Code(sliceDetails.Meta)
					nameField.StructType = nil
					nameField.SizeBytes = nameField.Type.Size()
					nameField.Lengths = sliceDetails.Lengths
					if sym != nil {
						sym.Lengths = sliceDetails.Lengths
					}

					// TODO: this should not be needed.
					if len(nameField.DeclarationSpecifiers) > 0 {
						nameField.DeclarationSpecifiers = append(declarationSpecifiersSlice(len(sliceDetails.Lengths)), nameField.DeclarationSpecifiers[1:]...)
					} else {
						nameField.DeclarationSpecifiers = []int{opcodetable.DeclarationBasic}
					}

					// Each index of a multi-dimensional slice field reads the next slice.
					if len(sliceDetails.Lengths) > 1 && derefOpFound(nameField, opcodetable.DerefArray) {
						for i, deref := range nameField.DereferenceOperations {
							if deref == opcodetable.DerefArray {
								nameField.DereferenceOperations[i] = opcodetable.DerefSlice
							}
						}
					} else {
						nameField.DereferenceOperations = append([]int{opcodetable.DerefPointer}, nameField.DereferenceOperations...)
					}

					break
				} else if nameField.NameGid == typeSignature.NameGid && typeSignature.Type == ast.TypeStruct {
					// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
					// Now an arena getter, site S0978.
					structDetails := prgrm.CXTypeSignatureStructFromArrayGet(typeSignature.Meta)
					nameField.Type = valuetypes.STRUCT
					nameField.SizeBytes = typeSignature.SizeGet(prgrm, false)
					nameField.StructType = structDetails.StructType
					if nameField.StructType != nil {
						strct = nameField.StructType
					}

					// TODO: this should not be needed.
					if len(nameField.DeclarationSpecifiers) > 0 {
						nameField.DeclarationSpecifiers = append([]int{opcodetable.DeclarationStruct}, nameField.DeclarationSpecifiers[1:]...)
					} else {
						nameField.DeclarationSpecifiers = []int{opcodetable.DeclarationStruct}
					}

					break
				} else if nameField.NameGid == typeSignature.NameGid && typeSignature.Type == ast.TypePointerStruct {
					// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
					// Now an arena getter, site S0979.
					structDetails := prgrm.CXTypeSignatureStructFromArrayGet(typeSignature.Meta)
					nameField.Type = valuetypes.POINTER
					nameField.SizeBytes = typeSignature.SizeGet(prgrm, false)
					nameField.StructType = structDetails.StructType
					if nameField.StructType != nil {
						strct = nameField.StructType
					}

					// TODO: this should not be needed.
					if len(nameField.DeclarationSpecifiers) > 0 {
						nameField.DeclarationSpecifiers = append([]int{opcodetable.DeclarationStruct, opcodetable.DeclarationPointer}, nameField.DeclarationSpecifiers[1:]...)
					} else {
						nameField.DeclarationSpecifiers = []int{opcodetable.DeclarationStruct}
					}

					break
				}

				nameField.Offset += typeSignature.Offset
			}
		}
	}
}

// GlobalSymbolGet tries to retrieve `ident` from `symPkg`'s globals if `ident` is not found in the local scope.
func GlobalSymbolGet(prgrm *ast.CXProgram, symbolTable *SymbolTable, symPkg *ast.CXPackage, ident stringpool.StringGid, details ast.CXArgumentDebugGid) {
	_, err := lookupSymbol(prgrm, symPkg.NameGid, ident, symbolTable)
	if err != nil {
		if glbl, err := symPkg.GlobalGet(prgrm, ident); err == nil {
			scopeGlobalsUse(prgrm, symPkg, ident, details)
			lastIdx := len(*&symbolTable.symbolsIndex) - 1

			// add name to symbols
			symbolTable.symbols = append(symbolTable.symbols, glbl.Index)
			(symbolTable.symbolsIndex)[lastIdx][SymbolTableKey{SymbolTableKeyPackage: symPkg.NameGid, SymbolTableKeyName: ident}] = len(symbolTable.symbols) - 1
		}
	}
}

// expressionLine returns the file and line of the CXOperationTypeLine marker before exprs[currIndex].
// It falls back to the parser position, which is the end of the function once the body is parsed.
func expressionLine(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) (ast.SourceFileGid, int) {
	if cxLine, err := prgrm.PreviousCXLineGet(exprs, currIndex); err == nil && cxLine.LineSourceIndex > 0 {
		return cxLine.FileName, cxLine.LineSourceIndex
	}
	return CurrentFile, LineNo
}

// releaseFunctionSymbols releases the signatures that lookupSymbol made for
// function names, with the argument each names and its debug record. Only
// the lookup that made one ever reads it.
func releaseFunctionSymbols(prgrm *ast.CXProgram, symbolTable *SymbolTable) {
	for _, typeSigIdx := range symbolTable.functionSymbols {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S1777.
		typeSig := prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)
		argDetails := typeSig.ArgDetails
		prgrm.CXArgRelease(ast.CXArgumentIndex(typeSig.Meta))
		prgrm.CXTypeSignatureRelease(typeSigIdx)
		prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugRelease(argDetails)
	}
	symbolTable.functionSymbols = nil
}

// LoopJumpsOutsideLoopReport reports a break or continue that no loop
// resolved, since IterationExpressions turns every one it owns into a jmp.
func LoopJumpsOutsideLoopReport(prgrm *ast.CXProgram, exprs []ast.CXExpression) {
	for i, expr := range exprs {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		var keyword ast.CXNameText
		if expr.BreakOperator(prgrm) {
			keyword = "break"
		} else if expr.ContinueOperator(prgrm) {
			keyword = "continue"
		} else {
			continue
		}
		file, line := CurrentFile, LineNo
		if i > 0 && exprs[i-1].Type == ast.CXOperationTypeLine {
			if cxLine, err := prgrm.CXLineGet(exprs[i-1].Index); err == nil {
				file, line = cxLine.FileName, cxLine.LineSourceIndex
			}
		}
		prgrm.CXProgramCompileErrorAddLine(ast.CompileErrorCodeLoopJumpOutsideLoop, file, line, ast.CompileErrorOperands{int64(prgrm.CXProgramNameIntern(keyword))})
	}
}

// typeSignatureUndefined reports whether the type of typeSig is not known
// yet, as for a temporary variable before its operator is typed.
func typeSignatureUndefined(prgrm *ast.CXProgram, typeSig *ast.CXTypeSignature) bool {
	if typeSig.Type == ast.TypeCXArgumentDeprecate {
		return prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta)).AssignmentElementGet(prgrm).Type == valuetypes.UNDEFINED
	}
	return typeSig.Type == ast.TypeUnused
}

// symbolFieldAccessPrimitiveCheck errors on a field of a symbol whose
// declared type is not a struct, as in x.y = 3 for an i32 x.
func symbolFieldAccessPrimitiveCheck(prgrm *ast.CXProgram, symTypeSignature, argTypeSignature *ast.CXTypeSignature) {
	if symTypeSignature.Type != ast.TypeCXArgumentDeprecate {
		return
	}
	sym := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(symTypeSignature.Meta))
	if len(sym.Fields) == 0 {
		return
	}
	prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodePrimitiveFieldAccess, symTypeSignature.ArgDetails, ast.CompileErrorOperands{int64(symTypeSignature.NameGid), ast.CompileErrorOperandIntern(prgrm, ast.FormattedTypeGet(prgrm, argTypeSignature))})
}

// checkSliceBuiltinTypes checks the element and result types of append,
// insert, resize, remove and copy against the type of their slice.
func checkSliceBuiltinTypes(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) {
	expression, err := prgrm.CXAtomicOpFromExpressionsGet(exprs, currIndex)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	expressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	if expressionOperator == nil || !expressionOperator.BuiltIn() {
		return
	}
	opcode := expressionOperator.Opcode
	var elementInput int
	switch opcode {
	case opcodetable.OpAppend:
		elementInput = 1
	case opcodetable.OpInsert:
		elementInput = 2
	case opcodetable.OpResize, opcodetable.OpRemove, opcodetable.OpCopy:
		elementInput = -1
	default:
		return
	}
	inputs := expression.InputsGet(prgrm)
	if len(inputs) == 0 {
		return
	}
	sliceTypeSig := prgrm.CXTypeSignatureFromArrayGet(inputs[0])
	sliceType := ast.FormattedTypeGet(prgrm, sliceTypeSig)
	if len(sliceType) < len("[]") || sliceType[:len("[]")] != "[]" {
		return
	}
	literal := opcode == opcodetable.OpAppend && bytes.HasPrefix(prgrm.CXProgramNameBytes(sliceTypeSig.NameGid), []byte(opcodetable.SliceLiteralPrefix))
	operandTypeCheck := func(typeSigIdx ast.CXTypeSignatureIndex, expectedType valuetypes.CXTypeName) {
		typeSig := prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)
		if typeSignatureUndefined(prgrm, typeSig) {
			return
		}
		temporary := TemporaryVariable(prgrm, typeSig.NameGid)
		receivedType := ast.FormattedTypeGet(prgrm, typeSig)
		if receivedType == expectedType {
			return
		}
		file, line := expressionLine(prgrm, exprs, currIndex)
		column := prgrm.CXProgramCompileErrorColumn(file, line)
		if literal {
			// The slice of a slice literal element is at the element.
			if sliceFile, sliceLine, sliceColumn := ast.CXArgumentDebugPosition(prgrm, sliceTypeSig.ArgDetails); sliceLine > 0 {
				file, line, column = sliceFile, sliceLine, sliceColumn
			}
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeSliceLiteralElementType, file, line, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, receivedType), ast.CompileErrorOperandIntern(prgrm, expectedType)})
			return
		}
		if sigFile, sigLine, sigColumn := ast.CXArgumentDebugPosition(prgrm, typeSig.ArgDetails); sigLine > 0 && !temporary {
			file, line, column = sigFile, sigLine, sigColumn
		}
		prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeSliceElementType, file, line, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, opcodetable.OpcodeNameOf(opcode)), ast.CompileErrorOperandIntern(prgrm, expectedType), ast.CompileErrorOperandIntern(prgrm, receivedType)})
	}
	if elementInput > 0 && elementInput < len(inputs) {
		operandTypeCheck(inputs[elementInput], sliceType[len("[]"):])
	}
	if opcode == opcodetable.OpCopy && len(inputs) > 1 {
		operandTypeCheck(inputs[1], sliceType)
		return
	}
	outputs := expression.OutputsGet(prgrm)
	if len(outputs) == 1 && !TemporaryVariable(prgrm, prgrm.CXTypeSignatureFromArrayGet(outputs[0]).NameGid) {
		operandTypeCheck(outputs[0], sliceType)
	}
}

// declarationSpecifiersSlice is DeclarationBasic and one DeclarationSlice per dimension,
// so st.m on an m [][]i32 field is [][]i32 and st.m[0] is []i32.
func declarationSpecifiersSlice(dimensions int) []int {
	specs := make([]int, 1, dimensions+1)
	specs[0] = opcodetable.DeclarationBasic
	for range dimensions {
		specs = append(specs, opcodetable.DeclarationSlice)
	}
	return specs
}

// incDecOperandMissing reports whether exprAtomicOp is an i++ or i-- that has
// no 1 yet, which PostfixExpressionIncDec leaves out.
func incDecOperandMissing(prgrm *ast.CXProgram, exprAtomicOp *ast.CXAtomicOperator) bool {
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(exprAtomicOp.Callee)
	if operator == nil || (operator.Opcode != opcodetable.OpAdd && operator.Opcode != opcodetable.OpSub) {
		return false
	}
	inputs, outputs := exprAtomicOp.InputsGet(prgrm), exprAtomicOp.OutputsGet(prgrm)
	if len(inputs) != 1 || len(outputs) != 1 || prgrm.CXTypeSignatureFromArrayGet(inputs[0]).NameGid != prgrm.CXTypeSignatureFromArrayGet(outputs[0]).NameGid {
		return false
	}
	return true
}

// incDecOperandAdd gives i++ and i-- the literal 1 of the type of i, which is
// known once the inputs are processed (skycoin/cx#450).
func incDecOperandAdd(prgrm *ast.CXProgram, exprAtomicOp *ast.CXAtomicOperator) {
	var one [8]byte
	typeCode := operatorOperandType(prgrm, exprAtomicOp.InputsGet(prgrm)[0])
	switch typeCode {
	case valuetypes.I8:
		valuetypes.I8Write(one[:], 0, 1)
	case valuetypes.I16:
		valuetypes.I16Write(one[:], 0, 1)
	case valuetypes.I64:
		valuetypes.I64Write(one[:], 0, 1)
	case valuetypes.UI8:
		valuetypes.UI8Write(one[:], 0, 1)
	case valuetypes.UI16:
		valuetypes.UI16Write(one[:], 0, 1)
	case valuetypes.UI32:
		valuetypes.UI32Write(one[:], 0, 1)
	case valuetypes.UI64:
		valuetypes.UI64Write(one[:], 0, 1)
	case valuetypes.F32:
		valuetypes.F32Write(one[:], 0, 1)
	case valuetypes.F64:
		valuetypes.F64Write(one[:], 0, 1)
	default:
		typeCode = valuetypes.I32
		valuetypes.I32Write(one[:], 0, 1)
	}
	literal := PrimaryWrite(prgrm, typeCode, one[:typeCode.Size()], false)
	exprAtomicOp.InputAdd(prgrm, ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, literal))
}

// checkOperatorSameType reports an operator whose operands differ in type at
// the line of the operator, not at the end of the function (skycoin/cx#450).
func checkOperatorSameType(prgrm *ast.CXProgram, exprs []ast.CXExpression, currIndex int) {
	expression := &prgrm.CXAtomicOps[exprs[currIndex].Index]
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	if operator == nil || !ast.OpcodeOperator(operator.Opcode) || len(expression.OutputsGet(prgrm)) == 0 || expressionOperandInvalid(prgrm, expression) {
		return
	}
	if err := checkSameNativeType(prgrm, &exprs[currIndex]); err != nil {
		file, line := expressionLine(prgrm, exprs, currIndex)
		prgrm.CXProgramCompileErrorAddLine(ast.CompileErrorCodeText, file, line, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, err.Error())})
	}
}

// shortDeclarationStructValue returns the type of the struct or of the field
// that a struct value read gives a short declaration, as in x := s.f.
func shortDeclarationStructValue(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) (valuetypes.Code, valuetypes.Code, valuetypes.Pointer, *ast.CXStruct) {
	details := prgrm.CXTypeSignatureStructFromArrayGet(sig.Meta)
	if len(details.Fields) > 0 {
		field := prgrm.CXArgGet(details.Fields[len(details.Fields)-1]).AssignmentElementGet(prgrm)
		if len(field.Lengths) > len(field.Indexes) {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return 0, 0, 0, nil
		}
		return field.Type, field.PointerTargetType, ast.ArgSizeGet(prgrm, field), field.StructType
	}
	if sig.Type == ast.TypePointerStruct && !sig.Deref {
		CompileErrorStatementAdd(prgrm, "type is not known")
		return 0, 0, 0, nil
	}
	return valuetypes.STRUCT, 0, details.StructType.StructSizeGet(prgrm), details.StructType
}

// shortDeclarationStructTypeSet gives arg the struct type of a struct value.
func shortDeclarationStructTypeSet(arg *ast.CXArgument, argType valuetypes.Code, structType *ast.CXStruct) {
	if structType == nil || argType != valuetypes.STRUCT {
		return
	}
	arg.StructType = structType
	arg.DeclarationSpecifiers = []int{opcodetable.DeclarationStruct}
}

// functionCallArguments joins the expressions of every argument and marks the
// last expression of each, which gives the value of the argument.
func functionCallArguments(arguments [][]ast.CXExpression) ([]ast.CXExpression, []bool) {
	var args []ast.CXExpression
	var argumentLast []bool
	for _, argument := range arguments {
		last := len(argument) - 1
		for last > 0 && argument[last].Type == ast.CXOperationTypeLine {
			last--
		}
		for i := range argument {
			args = append(args, argument[i])
			argumentLast = append(argumentLast, i == last)
		}
	}
	return args, argumentLast
}

// indexedFieldBaseDeref fixes the base of p[i].f before its fields are typed.
// A *[N]T reads through p before it indexes, a [N]*T or []*T keeps its
// pointer stride.
func indexedFieldBaseDeref(sym *ast.CXArgument, declared *ast.CXArgument) {
	specs := declared.DeclarationSpecifiers
	if pointerArrayElementPointerDeref(sym, declared) || pointerArrayIndexDeref(sym, declared) || len(sym.Indexes) == 0 || len(specs) < 2 || len(sym.DereferenceOperations) == 0 || sym.DereferenceOperations[0] != opcodetable.DerefArray {
		return
	}
	outer := specs[len(specs)-1]
	if (outer == opcodetable.DeclarationArray || outer == opcodetable.DeclarationSlice) && specs[len(specs)-2] == opcodetable.DeclarationPointer {
		if len(sym.DeclarationSpecifiers) > 0 && sym.DeclarationSpecifiers[0] == opcodetable.DeclarationBasic {
			sym.DeclarationSpecifiers = append(append([]int{}, specs...), sym.DeclarationSpecifiers[1:]...)
		}
	}
}

// pointerArrayElementStruct reports whether sym reads one whole struct element
// of the *[N]T or *[N][M]T declared, as (*p)[i] and p[i][j] do.
func pointerArrayElementStruct(sym *ast.CXArgument, declared *ast.CXArgument) bool {
	specs := declared.DeclarationSpecifiers
	if declared.StructType == nil || len(sym.Fields) > 0 || len(specs) < 3 || specs[0] != opcodetable.DeclarationStruct || specs[len(specs)-1] != opcodetable.DeclarationPointer {
		return false
	}
	dims := pointerArrayDimensions(specs[1 : len(specs)-1])
	return dims == len(specs)-2 && len(sym.Indexes) == dims && derefOpFound(sym, opcodetable.DerefPointer)
}

// pointerArrayDimensions returns how many specifiers of specs are arrays, or
// -1 when one is not.
func pointerArrayDimensions(specs []int) int {
	for _, spec := range specs {
		if spec != opcodetable.DeclarationArray {
			return -1
		}
	}
	return len(specs)
}

// pointerArrayIndexDeref makes p[i] on a *[N]T read through p before it
// indexes, as Go does, and reports whether p is so indexed.
func pointerArrayIndexDeref(sym *ast.CXArgument, declared *ast.CXArgument) bool {
	specs := declared.DeclarationSpecifiers
	if len(sym.Indexes) == 0 || len(specs) < 2 || len(sym.DereferenceOperations) == 0 || sym.DereferenceOperations[0] != opcodetable.DerefArray {
		return false
	}
	if specs[len(specs)-1] != opcodetable.DeclarationPointer || specs[len(specs)-2] != opcodetable.DeclarationArray {
		return false
	}
	if !derefOpFound(sym, opcodetable.DerefPointer) {
		sym.DereferenceOperations = append([]int{opcodetable.DerefPointer}, sym.DereferenceOperations...)
	}
	return true
}

// pointerArrayElementPointerDeref makes p[i].f on a *[N]*T and p[i][j].f on a
// *[N][M]*T read through p and then the element, with a pointer stride.
func pointerArrayElementPointerDeref(sym *ast.CXArgument, declared *ast.CXArgument) bool {
	specs := declared.DeclarationSpecifiers
	if len(sym.Fields) == 0 || len(specs) < 4 || specs[1] != opcodetable.DeclarationPointer || specs[len(specs)-1] != opcodetable.DeclarationPointer {
		return false
	}
	dims := pointerArrayDimensions(specs[2 : len(specs)-1])
	if dims < 1 || len(sym.Indexes) != dims {
		return false
	}
	ops := sym.DereferenceOperations
	if len(ops) > 0 && ops[0] == opcodetable.DerefPointer {
		ops = ops[1:]
	}
	if len(ops) != dims || pointerArrayDimensions(pointerArrayDerefSpecs(ops)) != dims {
		return false
	}
	sym.DereferenceOperations = append(append([]int{opcodetable.DerefPointer}, ops...), opcodetable.DerefPointer)
	if len(sym.DeclarationSpecifiers) > 0 && sym.DeclarationSpecifiers[0] == opcodetable.DeclarationBasic {
		sym.DeclarationSpecifiers = append(append([]int{}, specs...), sym.DeclarationSpecifiers[1:]...)
	}
	return true
}

// pointerArrayDerefSpecs maps array dereferences to array specifiers, so
// pointerArrayDimensions can count them.
func pointerArrayDerefSpecs(ops []int) []int {
	specs := make([]int, len(ops))
	for i, op := range ops {
		specs[i] = opcodetable.DeclarationIndexing
		if op == opcodetable.DerefArray {
			specs[i] = opcodetable.DeclarationArray
		}
	}
	return specs
}

// shortDeclarationReference reports whether the value sig of a short
// declaration is &v of a struct or atomic v, so the variable is a pointer.
func shortDeclarationReference(prgrm *ast.CXProgram, sig *ast.CXTypeSignature, argType valuetypes.Code) bool {
	if ast.CXTypeSignaturePassBy(prgrm, sig) != opcodetable.PassByReference || argType == valuetypes.POINTER {
		return false
	}
	if sig.Type == ast.TypeCXArgumentDeprecate {
		arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(sig.Meta)).AssignmentElementGet(prgrm)
		return len(arg.Lengths) == 0 && !arg.PointerTyped()
	}
	return sig.Type == ast.TypeAtomic || sig.Type == ast.TypeStruct
}

// shortDeclarationPointerSet makes arg, typed as the value v of x := &v, a
// pointer to it, as DeclarationSpecifiers does for *T.
func shortDeclarationPointerSet(arg *ast.CXArgument) {
	base := opcodetable.DeclarationBasic
	if arg.StructType != nil {
		base = opcodetable.DeclarationStruct
		arg.PointerTargetType = valuetypes.STRUCT
		arg.Type = valuetypes.POINTER
	} else if arg.Type == valuetypes.STR {
		arg.PointerTargetType = valuetypes.STR
		arg.Type = valuetypes.POINTER
	}
	arg.DeclarationSpecifiers = []int{base, opcodetable.DeclarationPointer}
	arg.SizeBytes = valuetypes.PointerSizeBytes
}

// assignmentTargetFormattedType is the type of the target of x = v. The
// target takes the PassBy of &v, which says how to copy, not its type.
func assignmentTargetFormattedType(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) valuetypes.CXTypeName {
	sigPassBy := sig.PassBy
	sig.PassBy = opcodetable.PassByValue
	defer func() { sig.PassBy = sigPassBy }()
	if sig.Type == ast.TypeCXArgumentDeprecate {
		arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(sig.Meta))
		argPassBy := arg.PassBy
		arg.PassBy = opcodetable.PassByValue
		defer func() { arg.PassBy = argPassBy }()
	}
	return ast.FormattedTypeGet(prgrm, sig)
}

// pointerTypeOfLastField reports whether arg, an access such as a[i].p or
// t.p, has the pointer type of its last field p rather than being a pointer.
// ArgFieldsCopy gives a pointer base the field type as PointerTargetType.
func pointerTypeOfLastField(prgrm *ast.CXProgram, arg *ast.CXArgument) bool {
	field := prgrm.CXArgFromArrayGet(arg.Fields[len(arg.Fields)-1])
	return field.PointerTyped() && arg.PointerTargetType != valuetypes.POINTER
}

// indexDerefsOfLengths makes each index of arg index a slice or an array as
// its dimension in lengths, outermost first, is a slice or an array, as
// a[i][j][k] on a [][2][]i32 indexes a slice, an array and a slice.
func indexDerefsOfLengths(arg *ast.CXArgument, lengths []valuetypes.Pointer) {
	index := 0
	for i, op := range arg.DereferenceOperations {
		if op != opcodetable.DerefArray && op != opcodetable.DerefSlice {
			continue
		}
		arg.DereferenceOperations[i] = opcodetable.DerefArray
		if index < len(lengths) && lengths[index] == 0 {
			arg.DereferenceOperations[i] = opcodetable.DerefSlice
		}
		index++
	}
}

// shortDeclarationCollectionType returns the type of the value sig names
// when it is an array or a slice, as s, m[0], r[1] and p.xs are.
// &a of such a value is a pointer to it.
func shortDeclarationCollectionType(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) (shortDeclarationType, bool) {
	reference := ast.CXTypeSignaturePassBy(prgrm, sig) == opcodetable.PassByReference
	t, ok := shortDeclarationCollectionValue(prgrm, sig, reference)
	if !ok || !reference {
		return t, ok
	}
	t.specs = append(t.specs, opcodetable.DeclarationPointer)
	t.sizeBytes = valuetypes.PointerSizeBytes
	if t.typeCode == valuetypes.STR || (t.structType != nil && t.typeCode != valuetypes.POINTER) {
		t.pointerTargetType, t.typeCode = t.typeCode, valuetypes.POINTER
	}
	return t, true
}

// shortDeclarationCollectionValue is shortDeclarationCollectionType for a
// value read by value.
func shortDeclarationCollectionValue(prgrm *ast.CXProgram, sig *ast.CXTypeSignature, reference bool) (shortDeclarationType, bool) {
	switch sig.Type {
	case ast.TypeArrayAtomic, ast.TypeSliceAtomic, ast.TypePointerArrayAtomic, ast.TypePointerSliceAtomic:
		pointer := sig.Type == ast.TypePointerArrayAtomic || sig.Type == ast.TypePointerSliceAtomic
		if pointer && !sig.Deref {
			return shortDeclarationType{}, false
		}
		details := prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta)
		if len(details.Indexes) >= len(details.Lengths) {
			return shortDeclarationType{}, false
		}
		slice := sig.Type == ast.TypeSliceAtomic || sig.Type == ast.TypePointerSliceAtomic
		lengths := append([]valuetypes.Pointer{}, details.Lengths[len(details.Indexes):]...)
		specs := []int{opcodetable.DeclarationBasic}
		for i := len(lengths) - 1; i >= 0; i-- {
			if slice && lengths[i] == 0 {
				specs = append(specs, opcodetable.DeclarationSlice)
			} else {
				specs = append(specs, opcodetable.DeclarationArray)
			}
		}
		typ := valuetypes.Code(details.Meta)
		return shortDeclarationType{typeCode: typ, sizeBytes: typ.Size(), specs: specs, lengths: lengths}, true
	case ast.TypeCXArgumentDeprecate:
		return shortDeclarationElementType(prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta)).AssignmentElementGet(prgrm), reference)
	case ast.TypeStruct, ast.TypePointerStruct:
		fields := prgrm.CXTypeSignatureStructFromArrayGet(sig.Meta).Fields
		if len(fields) == 0 {
			return shortDeclarationType{}, false
		}
		return shortDeclarationElementType(prgrm.CXArgGet(fields[len(fields)-1]).AssignmentElementGet(prgrm), reference)
	}
	return shortDeclarationType{}, false
}

// shortDeclarationElementType returns the type of the array or slice elt
// reads, whose specifiers ArgFieldsCopy has stripped of its indexes. The
// caller adds the pointer of &a.
func shortDeclarationElementType(elt *ast.CXArgument, reference bool) (shortDeclarationType, bool) {
	specs := elt.DeclarationSpecifiers
	if reference && len(specs) > 0 && specs[len(specs)-1] == opcodetable.DeclarationPointer {
		specs = specs[:len(specs)-1]
	}
	if len(specs) < 2 {
		return shortDeclarationType{}, false
	}
	if outer := specs[len(specs)-1]; outer != opcodetable.DeclarationArray && outer != opcodetable.DeclarationSlice {
		return shortDeclarationType{}, false
	}
	dims := 0
	for _, spec := range specs {
		switch spec {
		case opcodetable.DeclarationArray, opcodetable.DeclarationSlice:
			dims++
		case opcodetable.DeclarationIndexing, opcodetable.DeclarationDeref:
			return shortDeclarationType{}, false
		}
	}
	if len(elt.Lengths) < dims {
		return shortDeclarationType{}, false
	}
	return shortDeclarationType{
		typeCode:          elt.Type,
		pointerTargetType: elt.PointerTargetType,
		sizeBytes:         elt.SizeBytes,
		specs:             append([]int{}, specs...),
		lengths:           append([]valuetypes.Pointer{}, elt.Lengths[len(elt.Lengths)-dims:]...),
		structType:        elt.StructType,
		functionInputs:    elt.Inputs,
		functionOutputs:   elt.Outputs,
	}, true
}

// shortDeclarationCollectionSet gives the variable decl declares the array or
// slice type t, and makes assign read it again. It reports whether it could.
func shortDeclarationCollectionSet(prgrm *ast.CXProgram, decl, assign *ast.CXAtomicOperator, t shortDeclarationType, offset *valuetypes.Pointer) bool {
	declSig := prgrm.CXTypeSignatureFromArrayGet(decl.OutputsGet(prgrm)[0])
	outSig := prgrm.CXTypeSignatureFromArrayGet(assign.OutputsGet(prgrm)[0])
	if declSig.Type != ast.TypeCXArgumentDeprecate || outSig.Type != ast.TypeCXArgumentDeprecate {
		return false
	}
	declArg := prgrm.CXArgGet(ast.CXArgumentIndex(declSig.Meta))
	reserved := ast.ArgSizeGet(prgrm, declArg)
	declArg.Type, declArg.PointerTargetType, declArg.SizeBytes = t.typeCode, t.pointerTargetType, t.sizeBytes
	declArg.DeclarationSpecifiers, declArg.Lengths, declArg.StructType = t.specs, t.lengths, t.structType
	declArg.Inputs, declArg.Outputs = t.functionInputs, t.functionOutputs
	if sizeBytes := ast.ArgSizeGet(prgrm, declArg); sizeBytes > reserved {
		declArg.Offset = *offset
		updateSymbolsTableOffsetAdd(prgrm, declSig, offset, sizeBytes)
	}
	ast.RetypeCXTypeSignatureOfCXArg(prgrm, declSig, declArg)

	fn, err := prgrm.CurrentFunctionGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return false
	}
	var sym *ast.CXArgument
	if declSig.Type == ast.TypeCXArgumentDeprecate {
		sym = declArg
	}
	gcRootsDeclare(prgrm, fn, declSig, sym)

	outArg := prgrm.CXArgGet(ast.CXArgumentIndex(outSig.Meta))
	outArg.DeclarationSpecifiers, outArg.Lengths, outArg.DereferenceOperations = nil, nil, nil
	ArgFieldsCopy(prgrm, outSig, declSig)
	if outSig.Type == ast.TypeCXArgumentDeprecate {
		SliceDereferenceSet(prgrm, ast.CXArgumentIndex(outSig.Meta))
	}
	return true
}

// typeSignatureInvalid reports whether typeSig is a types.INVALID placeholder,
// a value whose compile error is already recorded.
func typeSignatureInvalid(prgrm *ast.CXProgram, typeSig *ast.CXTypeSignature) bool {
	switch typeSig.Type {
	case ast.TypeCXArgumentDeprecate:
		arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta))
		return arg.Type == valuetypes.INVALID || arg.AssignmentElementGet(prgrm).Type == valuetypes.INVALID
	case ast.TypeAtomic, ast.TypePointerAtomic:
		return valuetypes.Code(typeSig.Meta) == valuetypes.INVALID
	}
	return false
}

// expressionOperandInvalid reports whether an input or output of expression
// is a types.INVALID placeholder, or its operator stands for a missing function.
func expressionOperandInvalid(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator) bool {
	if functionInvalid(prgrm, prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)) {
		return true
	}
	for _, typeSigIdx := range expression.InputsGet(prgrm) {
		if typeSignatureInvalid(prgrm, prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)) {
			return true
		}
	}
	for _, typeSigIdx := range expression.OutputsGet(prgrm) {
		if typeSignatureInvalid(prgrm, prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)) {
			return true
		}
	}
	return false
}

// invalidFunctionIndex adds a function that stands for the missing function
// name, so that its call is typed. It takes any inputs and returns one
// types.INVALID result, and the type checks skip its calls.
func invalidFunctionIndex(prgrm *ast.CXProgram, pkgIdx ast.CXPackageIndex, functionName stringpool.StringGid) ast.CXFunctionGid {
	gid, fn := ast.FunctionMake(prgrm, functionName, CurrentFile, LineNo)
	fn.Package = pkgIdx
	_, input := ast.ArgumentMake(prgrm, prgrm.CXProgramNameIntern("input"), CurrentFile, LineNo)
	fn.InputAdd(prgrm, input.TypeSet(valuetypes.UNDEFINED))
	_, output := ast.ArgumentMake(prgrm, prgrm.CXProgramNameIntern("output"), CurrentFile, LineNo)
	fn.OutputAdd(prgrm, output.TypeSet(valuetypes.INVALID))
	return gid
}

// functionInvalid reports whether fn is a function of invalidFunctionIndex.
func functionInvalid(prgrm *ast.CXProgram, fn *ast.CXFunction) bool {
	if fn == nil || fn.BuiltIn() {
		return false
	}
	outputs := fn.OutputsGet(prgrm)
	return len(outputs) == 1 && typeSignatureInvalid(prgrm, prgrm.CXTypeSignatureFromArrayGet(outputs[0]))
}

// dereferenceNonPointer records a use of a symbol, sym, that dereferences
// more pointers than its declaration, declared, has, as *x of an i32 x. The
// use then has types.INVALID, so its uses report nothing more.
func dereferenceNonPointer(prgrm *ast.CXProgram, sym *ast.CXTypeSignature, declared *ast.CXTypeSignature) bool {
	if sym.Type != ast.TypeCXArgumentDeprecate {
		return false
	}
	use := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(sym.Meta))
	if len(use.Fields) > 0 || len(use.Indexes) > 0 {
		return false
	}
	var depth int
	switch declared.Type {
	case ast.TypeAtomic, ast.TypeArrayAtomic, ast.TypeSliceAtomic, ast.TypeStruct:
	case ast.TypeCXArgumentDeprecate:
		specs := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(declared.Meta)).DeclarationSpecifiers
		for i := len(specs) - 1; i >= 0 && specs[i] == opcodetable.DeclarationPointer; i-- {
			depth++
		}
	default:
		return false
	}
	for _, spec := range use.DeclarationSpecifiers {
		switch spec {
		case opcodetable.DeclarationBasic:
		case opcodetable.DeclarationPointer:
			depth++
		case opcodetable.DeclarationDeref:
			depth--
			if depth < 0 {
				prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeDereferenceNonPointer, use.ArgDetails, ast.CompileErrorOperands{int64(StripNameNumber(prgrm, use.NameGid)), ast.CompileErrorOperandIntern(prgrm, ast.FormattedTypeGet(prgrm, declared))})
				use.Type, use.SizeBytes = valuetypes.INVALID, 0
				return true
			}
		default:
			return false
		}
	}
	return false
}

// argumentIndexedElement reports whether sig names an element, tmp[i], of
// a literal LiteralCompound builds, which has its type from the literal.
func argumentIndexedElement(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) bool {
	if sig.Type != ast.TypeCXArgumentDeprecate {
		return false
	}
	arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(sig.Meta))
	return len(arg.Indexes) > 0 && literalTypeCompound(arg)
}

// copyArgFieldsDeclarationSite reports whether sym sits where arg is declared,
// which a use on the line of the declaration, as in func f() (r [2]i32) { r[1] = 2 }, does not.
func copyArgFieldsDeclarationSite(prgrm *ast.CXProgram, sym *ast.CXArgument, arg *ast.CXArgument) bool {
	for _, spec := range sym.DeclarationSpecifiers {
		if spec == opcodetable.DeclarationIndexing {
			// An element, as tmp[i] of a literal on the line of tmp is.
			return false
		}
	}
	_, symLine := ast.CXArgumentDebugFileLine(prgrm, sym.ArgDetails)
	_, argLine := ast.CXArgumentDebugFileLine(prgrm, arg.ArgDetails)
	if symLine != argLine {
		return false
	}
	if sym.ArgDetails == ast.CXArgumentDebugGidNil || arg.ArgDetails == ast.CXArgumentDebugGidNil {
		return true
	}
	symColumn := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(sym.ArgDetails).FileColumn
	argColumn := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(arg.ArgDetails).FileColumn
	return symColumn == argColumn
}

// symbolFieldsAfterNonStruct records the access of the fields after field,
// whose type inFld is not a struct, as h.c.radius of an i32 c, unless the
// type of field is invalid, as that of a struct of a failed import is. The
// fields after it then have no type, so their uses report nothing more.
func symbolFieldsAfterNonStruct(prgrm *ast.CXProgram, field *ast.CXArgument, inFld *ast.CXTypeSignature, after []ast.CXArgumentIndex) {
	if !typeSignatureInvalid(prgrm, inFld) {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodePrimitiveFieldAccess, prgrm.CXArgFromArrayGet(after[0]).ArgDetails, ast.CompileErrorOperands{int64(field.NameGid), ast.CompileErrorOperandIntern(prgrm, ast.FormattedTypeGet(prgrm, inFld))})
	}
	for _, fieldIdx := range after {
		prgrm.CXArgFromArrayGet(fieldIdx).Type = valuetypes.INVALID
	}
}

// shortDeclarationPointerType returns the type of the value sig names when
// it is a variable of a pointer type, as p of a *str, **i32, *[]T or *T is,
// or &v of such a variable.
func shortDeclarationPointerType(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) (shortDeclarationType, bool) {
	var targetArgument ast.CXArgument
	switch sig.Type {
	case ast.TypePointerAtomic, ast.TypePointerStruct, ast.TypePointerArrayAtomic, ast.TypePointerSliceAtomic:
		var ok bool
		if targetArgument, ok = typeSignatureArgument(prgrm, sig); !ok {
			return shortDeclarationType{}, false
		}
	case ast.TypeCXArgumentDeprecate:
		arg := prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta))
		specs := arg.DeclarationSpecifiers
		if len(arg.Indexes) > 0 || len(arg.Fields) > 0 || len(arg.DereferenceOperations) > 0 || len(specs) < 2 || specs[len(specs)-1] != opcodetable.DeclarationPointer {
			return shortDeclarationType{}, false
		}
		argumentTypeCopy(&targetArgument, arg)
		// &v of an argument has the pointer in its specifiers already.
		return shortDeclarationTypeOf(&targetArgument), true
	default:
		return shortDeclarationType{}, false
	}
	if ast.CXTypeSignaturePassBy(prgrm, sig) == opcodetable.PassByReference {
		DeclarationSpecifiers(&targetArgument, nil, opcodetable.DeclarationPointer)
	}
	return shortDeclarationTypeOf(&targetArgument), true
}

// typeSignatureArgument returns the argument a declaration of the type of
// sig makes, for a signature that is not an argument and reads no index,
// field or dereference.
func typeSignatureArgument(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) (ast.CXArgument, bool) {
	var arg ast.CXArgument
	if sig.Deref {
		return arg, false
	}
	switch sig.Type {
	case ast.TypeAtomic, ast.TypePointerAtomic:
		arg.Type, arg.SizeBytes = valuetypes.Code(sig.Meta), valuetypes.Code(sig.Meta).Size()
		arg.DeclarationSpecifiers = []int{opcodetable.DeclarationBasic}
	case ast.TypeStruct, ast.TypePointerStruct:
		details := prgrm.CXTypeSignatureStructFromArrayGet(sig.Meta)
		if len(details.Fields) > 0 || details.StructType == nil {
			return arg, false
		}
		arg.Type, arg.StructType, arg.SizeBytes = valuetypes.STRUCT, details.StructType, details.StructType.StructSizeGet(prgrm)
		arg.DeclarationSpecifiers = []int{opcodetable.DeclarationStruct}
	case ast.TypeArrayAtomic, ast.TypePointerArrayAtomic, ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		details := prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta)
		if len(details.Indexes) > 0 {
			return arg, false
		}
		arg.Type, arg.SizeBytes = valuetypes.Code(details.Meta), valuetypes.Code(details.Meta).Size()
		arg.DeclarationSpecifiers = []int{opcodetable.DeclarationBasic}
		slice := sig.Type == ast.TypeSliceAtomic || sig.Type == ast.TypePointerSliceAtomic
		for range details.Lengths {
			if slice {
				DeclarationSpecifiers(&arg, nil, opcodetable.DeclarationSlice)
			} else {
				arg.DeclarationSpecifiers = append(arg.DeclarationSpecifiers, opcodetable.DeclarationArray)
			}
		}
		if !slice {
			arg.Lengths = append([]valuetypes.Pointer(nil), details.Lengths...)
		}
	default:
		return arg, false
	}
	switch sig.Type {
	case ast.TypePointerAtomic, ast.TypePointerStruct, ast.TypePointerArrayAtomic, ast.TypePointerSliceAtomic:
		DeclarationSpecifiers(&arg, nil, opcodetable.DeclarationPointer)
	}
	return arg, true
}

// symbolFieldTypeSet gives nameField, a field sym reads, the type of the
// struct field it names.
func symbolFieldTypeSet(nameField *ast.CXArgument, field *ast.CXArgument, sym *ast.CXArgument) {
	nameField.Type = field.Type
	nameField.Lengths = field.Lengths
	nameField.SizeBytes = field.SizeBytes
	nameField.PointerTargetType = field.PointerTargetType
	nameField.StructType = field.StructType
	nameField.Inputs, nameField.Outputs = field.Inputs, field.Outputs

	if sym != nil {
		sym.Lengths = field.Lengths
	}

	if len(nameField.DeclarationSpecifiers) > 0 {
		nameField.DeclarationSpecifiers = append(append([]int(nil), field.DeclarationSpecifiers...), nameField.DeclarationSpecifiers[1:]...)
	} else {
		nameField.DeclarationSpecifiers = field.DeclarationSpecifiers
	}

	if field.SliceTyped() {
		nameField.DereferenceOperations = append([]int{opcodetable.DerefPointer}, nameField.DereferenceOperations...)
	}
	if field.ArraySliceDimensions() > 0 {
		indexDerefsOfLengths(nameField, field.Lengths)
	}
	if field.SliceArrayDimensions() > 0 && derefOpFound(nameField, opcodetable.DerefArray) {
		nameField.DereferenceOperations = nameField.DereferenceOperations[1:]
		indexDerefsOfLengths(nameField, field.Lengths)
	}

	nameField.PassBy = field.PassBy
}

// symbolFieldCompound reports whether the field of signature sig, made into
// field, is a pointer to an array or slice, or an array of arrays.
func symbolFieldCompound(sig *ast.CXTypeSignature, field *ast.CXArgument) bool {
	switch sig.Type {
	case ast.TypePointerArrayAtomic, ast.TypePointerSliceAtomic:
		return true
	case ast.TypeArrayAtomic:
		return len(field.Lengths) > 1
	}
	return false
}

// outputlessCallInvalidate reports expression, a call of operator, a
// function with no results, used as a value at file and line. The call
// becomes a stand in typed types.INVALID, so its uses report nothing more.
func outputlessCallInvalidate(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator, operator *ast.CXFunction, file ast.SourceFileGid, line int) *ast.CXFunction {
	prgrm.CXProgramCompileErrorAddLine(ast.CompileErrorCodeFunctionResultMissing, file, line, ast.CompileErrorOperands{int64(operator.NameGid)})
	expression.Callee = invalidFunctionIndex(prgrm, expression.Package, operator.NameGid)
	return prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
}

// outputlessValueCheck reports the value exprs when it ends in a call of a
// function with no results, and makes the call a stand in typed
// types.INVALID, see outputlessCallInvalidate.
func outputlessValueCheck(prgrm *ast.CXProgram, exprs []ast.CXExpression) {
	valueCheck(prgrm, exprs, false)
}

// SingleValueCheck reports the value exprs when it ends in a call of a
// function with no results or with more than one, as Go does, and makes the
// call a stand in typed types.INVALID.
func SingleValueCheck(prgrm *ast.CXProgram, exprs []ast.CXExpression) {
	valueCheck(prgrm, exprs, true)
}

// valueCheck is outputlessValueCheck, and SingleValueCheck when single is
// true.
func valueCheck(prgrm *ast.CXProgram, exprs []ast.CXExpression, single bool) {
	for i := len(exprs) - 1; i >= 0; i-- {
		if exprs[i].Type == ast.CXOperationTypeLine {
			continue
		}
		expression := &prgrm.CXAtomicOps[exprs[i].Index]
		operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
		if operator == nil || exprs[i].TypeMethodCall() || len(expression.OutputsGet(prgrm)) > 0 {
			return
		}
		results := operator.OutputsGet(prgrm)
		if len(results) == 1 || len(results) > 1 && !single {
			return
		}
		file, line := CurrentFile, LineNo
		if cxLine, err := prgrm.PreviousCXLineGet(exprs, i); err == nil && cxLine.LineSourceIndex > 0 {
			file, line = cxLine.FileName, cxLine.LineSourceIndex
		}
		if len(results) == 0 {
			outputlessCallInvalidate(prgrm, expression, operator, file, line)
			return
		}
		var resultsText ast.CompileErrorDescriptionText
		for resultIndex, resultSignature := range results {
			if resultIndex > 0 {
				resultsText += ", "
			}
			sig := prgrm.CXTypeSignatureFromArrayGet(resultSignature)
			if resultName := prgrm.CXProgramNameText(StripNameNumber(prgrm, sig.NameGid)); resultName != "" {
				resultsText += ast.CompileErrorDescriptionText(resultName) + " "
			}
			resultsText += ast.CompileErrorDescriptionText(ast.FormattedTypeGet(prgrm, sig))
		}
		prgrm.CXProgramCompileErrorAddLine(ast.CompileErrorCodeMultipleValueSingle, file, line, ast.CompileErrorOperands{int64(operator.NameGid), ast.CompileErrorOperandIntern(prgrm, resultsText)})
		expression.Callee = invalidFunctionIndex(prgrm, expression.Package, operator.NameGid)
		return
	}
}

// valueFormattedType is the type of the value sig gives, which is &p, a
// pointer to the pointer p, when sig is a pointer variable read by reference.
func valueFormattedType(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) valuetypes.CXTypeName {
	typ := ast.FormattedTypeGet(prgrm, sig)
	if sig.PassBy != opcodetable.PassByReference || sig.Deref {
		return typ
	}
	switch sig.Type {
	case ast.TypePointerAtomic, ast.TypePointerArrayAtomic, ast.TypePointerSliceAtomic:
		return "*" + typ
	case ast.TypePointerStruct:
		if len(prgrm.CXTypeSignatureStructFromArrayGet(sig.Meta).Fields) == 0 {
			return "*" + typ
		}
	}
	return typ
}
