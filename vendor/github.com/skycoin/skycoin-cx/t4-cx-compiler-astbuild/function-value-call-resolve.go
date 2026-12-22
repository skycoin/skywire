package astbuild

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// functionValueNamed reports whether name, called as name(x) where pkg has
// no function of that name, is a local variable, a parameter or a global,
// which may hold a function value (skycoin-cx#895). A name that is none of
// them is still reported as a missing function.
func functionValueNamed(prgrm *ast.CXProgram, pkg *ast.CXPackage, symbolName stringpool.StringGid) bool {
	if fn, err := prgrm.CurrentFunctionGet(); err == nil {
		if fn.LocalVariableDeclared(symbolName) {
			return true
		}
		for _, inputIdx := range fn.InputsGet(prgrm) {
			if StripNameNumber(prgrm, prgrm.CXTypeSignatureFromArrayGet(inputIdx).NameGid) == symbolName {
				return true
			}
		}
	}
	_, err := pkg.GlobalGet(prgrm, symbolName)
	return err == nil
}

// functionValueCallResolve resolves f(x), the call in the method call form
// whose first input f has no fields, once the symbol table gives the type of
// f. f, or the element fs[i] names, must be of a function type, and the
// callee becomes an OpFunctionValueCall native whose inputs are the value and
// the inputs of the type and whose outputs are its outputs, so TypesCheck
// compares x with them.
func functionValueCallResolve(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator, function *ast.CXArgument, symbolTable *SymbolTable) bool {
	functionPkg, err := prgrm.PackageFromArrayGet(function.Package)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return false
	}
	GlobalSymbolGet(prgrm, symbolTable, functionPkg, function.NameGid, function.ArgDetails)
	symbolTypeSig, err := lookupSymbol(prgrm, functionPkg.NameGid, function.NameGid, symbolTable)
	if err != nil {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeIdentifierMissing, function.ArgDetails, ast.CompileErrorOperands{int64(function.NameGid)})
		methodCallInvalidate(prgrm, expression)
		return false
	}
	if symbolTypeSig.Type != ast.TypeCXArgumentDeprecate || !functionTypeElement(prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(symbolTypeSig.Meta)), len(function.Indexes)) {
		functionValueCallInvalid(prgrm, expression, function, symbolTypeSig)
		return false
	}
	return functionValueCalleeSet(prgrm, expression, prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(symbolTypeSig.Meta)), function.NameGid)
}

// functionTypeElement reports whether declared, read with indexCount
// indexes, is a value of a function type: a func type, or a slice or array
// of them indexed down to one.
func functionTypeElement(declared *ast.CXArgument, indexCount int) bool {
	specs := declared.DeclarationSpecifiers
	if len(specs) != 1+indexCount || specs[0] != opcodetable.DeclarationFunc {
		return false
	}
	for _, spec := range specs[1:] {
		if spec != opcodetable.DeclarationSlice && spec != opcodetable.DeclarationArray {
			return false
		}
	}
	return true
}

// functionValueCalleeSet makes the callee of expression an OpFunctionValueCall
// of the function type of declared, a variable, parameter, field or element,
// named calleeName in the errors of the call.
func functionValueCalleeSet(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator, declared *ast.CXArgument, calleeName stringpool.StringGid) bool {
	functionArgument := ast.Param(valuetypes.FUNC)
	functionArgument.DeclarationSpecifiers = []int{opcodetable.DeclarationFunc}
	functionArgument.Inputs, functionArgument.Outputs = declared.Inputs, declared.Outputs
	inputs := []*ast.CXArgument{functionArgument}
	for _, inputIdx := range declared.Inputs {
		inputs = append(inputs, prgrm.CXArgFromArrayGet(inputIdx))
	}
	var outputs []*ast.CXArgument
	for _, outputIdx := range declared.Outputs {
		outputs = append(outputs, prgrm.CXArgFromArrayGet(outputIdx))
	}
	expression.Callee = prgrm.NativeFunctionInArrayAdd(&ast.CXNativeFunction{Opcode: opcodetable.OpFunctionValueCall, Inputs: inputs, Outputs: outputs})
	prgrm.CxIrState.CxIrStateFunctionGetOrNil(expression.Callee).NameGid = StripNameNumber(prgrm, calleeName)
	if !callResultsType(prgrm, expression) {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeText, declared.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, "the call uses a result the function type "+string(ast.ArgumentFormattedType(prgrm, functionArgument))+" does not have")})
		methodCallInvalidate(prgrm, expression)
		return false
	}
	return true
}

// functionValueCallInvalid records the call of a value that is not of a
// function type, such as n(1) for an i32 n.
func functionValueCallInvalid(prgrm *ast.CXProgram, expression *ast.CXAtomicOperator, function *ast.CXArgument, symbolTypeSig *ast.CXTypeSignature) {
	errorText := "cannot call '" + string(prgrm.CXProgramNameText(function.NameGid)) + "' of type '" + string(ast.FormattedTypeGet(prgrm, symbolTypeSig)) + "', it is not a function"
	prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeText, function.ArgDetails, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, errorText)})
	methodCallInvalidate(prgrm, expression)
}

// shortDeclarationFunctionTypeSet gives target of target := source, where
// source is a function value or the name of a function, the function type of
// source (skycoin-cx#895).
func shortDeclarationFunctionTypeSet(prgrm *ast.CXProgram, target *ast.CXArgument, sourceTypeSig *ast.CXTypeSignature) {
	var source *ast.CXArgument
	switch sourceTypeSig.Type {
	case ast.TypeCXArgumentDeprecate:
		source = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(sourceTypeSig.Meta)).AssignmentElementGet(prgrm)
	case ast.TypeStruct, ast.TypePointerStruct:
		// p.f of a struct p reads the field last in the fields of the signature.
		fields := prgrm.CXTypeSignatureStructFromArrayGet(sourceTypeSig.Meta).Fields
		if len(fields) == 0 {
			return
		}
		source = prgrm.CXArgGet(fields[len(fields)-1]).AssignmentElementGet(prgrm)
	default:
		return
	}
	if source.Type != valuetypes.FUNC {
		return
	}
	target.DeclarationSpecifiers = []int{opcodetable.DeclarationFunc}
	target.SizeBytes = valuetypes.FUNC.Size()
	if functionTypeDeclared(source) {
		target.Inputs, target.Outputs = source.Inputs, source.Outputs
		return
	}
	function, found := functionReferenceTarget(prgrm, sourceTypeSig)
	if !found {
		return
	}
	fn := prgrm.CxIrState.CxIrStateFunctionGetOrNil(function)
	target.Inputs = functionParameterArguments(prgrm, fn.InputsGet(prgrm))
	target.Outputs = functionParameterArguments(prgrm, fn.OutputsGet(prgrm))
}

// functionParameterArguments returns the inputs or outputs of a function as
// the arguments of a function type, which holds arguments.
func functionParameterArguments(prgrm *ast.CXProgram, parameters []ast.CXTypeSignatureIndex) []ast.CXArgumentIndex {
	arguments := make([]ast.CXArgumentIndex, 0, len(parameters))
	for _, parameterIdx := range parameters {
		parameter := prgrm.CXTypeSignatureFromArrayGet(parameterIdx)
		if parameter.Type == ast.TypeCXArgumentDeprecate {
			arguments = append(arguments, ast.CXArgumentIndex(parameter.Meta))
			continue
		}
		argument, _ := typeSignatureArgument(prgrm, parameter)
		arguments = append(arguments, prgrm.CXArgInArrayAdd(&argument))
	}
	return arguments
}
