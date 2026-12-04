package astbuild

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// functionReferenceInputsResolve replaces each argument passed where a native
// takes a function reference (ast.ConstCXArgFunc) with an i64 literal holding
// the CXFunctionGid of the function it names, so the opcode reads the
// function without a name lookup at run time (#432). An argument that is not
// a function name is a compile error.
func functionReferenceInputsResolve(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator) {
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee)
	if operator == nil || !operator.BuiltIn() || expression.Inputs == nil {
		return
	}
	expected := operator.InputsGet(prgrm)
	received := expression.Inputs.Fields
	for i := 0; i < len(expected) && i < len(received); i++ {
		if !functionReferenceParameter(prgrm, expected[i]) {
			continue
		}
		receivedTypeSig := prgrm.CXTypeSignatureFromArrayGet(received[i])
		function, found := functionReferenceTarget(prgrm, receivedTypeSig)
		if !found && !functionReferenceUnresolved(prgrm, receivedTypeSig) {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeFunctionReferenceInput, receivedTypeSig.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, expressionOperatorName(prgrm, operator)), int64(i + 1), ast.CompileErrorOperandIntern(prgrm, valueFormattedType(prgrm, receivedTypeSig))})
			continue
		}
		if !found {
			continue
		}
		var literal [8]byte
		valuetypes.I64Write(literal[:], 0, int64(function))
		received[i] = ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, PrimaryWrite(prgrm, valuetypes.I64, literal[:], false))
	}
}

// functionReferenceParameter reports a native input declared as a function
// reference.
func functionReferenceParameter(prgrm *ast.CXProgram, typeSigIdx ast.CXTypeSignatureIndex) bool {
	typeSig := prgrm.CXTypeSignatureFromArrayGet(typeSigIdx)
	if typeSig.Type != ast.TypeCXArgumentDeprecate {
		return false
	}
	return prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta)).Type == valuetypes.FUNC
}

// functionReferenceUnresolved reports a name that is neither a variable nor a
// function, which lookupSymbol has reported already.
func functionReferenceUnresolved(prgrm *ast.CXProgram, typeSig *ast.CXTypeSignature) bool {
	if typeSig.Type != ast.TypeCXArgumentDeprecate {
		return false
	}
	return prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta)).Type == valuetypes.IDENTIFIER
}

// functionReferenceTarget returns the function an argument names, the
// argument lookupSymbol typed as a function when it found no variable.
func functionReferenceTarget(prgrm *ast.CXProgram, typeSig *ast.CXTypeSignature) (ast.CXFunctionGid, bool) {
	if typeSig.Type != ast.TypeCXArgumentDeprecate {
		return ast.CXFunctionGidNil, false
	}
	arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSig.Meta))
	if arg.Type != valuetypes.FUNC || len(arg.Fields) != 0 || len(arg.Indexes) != 0 {
		return ast.CXFunctionGidNil, false
	}
	pkg, err := prgrm.PackageFromArrayGet(arg.Package)
	if err != nil {
		return ast.CXFunctionGidNil, false
	}
	fn, err := pkg.FunctionGet(prgrm, StripNameNumber(prgrm, arg.NameGid))
	if err != nil {
		return ast.CXFunctionGidNil, false
	}
	return prgrm.CXProgramFunctionGid(fn), true
}
