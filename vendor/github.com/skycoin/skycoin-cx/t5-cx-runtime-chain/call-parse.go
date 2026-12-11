package chain

import (
	"slices"
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	// GCREACH: t3-cx-core-ast owns the heap. chainCallInputs allocates the str
	// arguments, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// callPackageDefault is the package of a call that names a function
// without one.
const callPackageDefault ast.CXNameText = "main"

// callFunctionSplit returns the package and the function text names, as
// package.function or as function alone for a function of main.
func callFunctionSplit(text CallFunctionReferenceText) (ast.CXNameText, ast.CXNameText, *Refusal) {
	dot := callFunctionDotLast(text)
	if dot < 0 {
		text = CallFunctionReferenceText(callPackageDefault) + "." + text
		dot = len(callPackageDefault)
	}
	if dot == 0 || dot == len(text)-1 {
		return "", "", refusalNew(RefusalCodeCall, "call %s: want package.function", text)
	}
	return ast.CXNameText(text[:dot]), ast.CXNameText(text[dot+1:]), nil
}

// callFunctionDotLast returns the index of the last . of text, or -1.
func callFunctionDotLast(text CallFunctionReferenceText) int {
	for index := len(text) - 1; index >= 0; index-- {
		if text[index] == '.' {
			return index
		}
	}
	return -1
}

// callListed says whether a call under spec may name function of the
// package packageName.
func callListed(spec Spec, packageName ast.CXNameText, function ast.CXNameText) bool {
	if spec.SpecCalls == nil {
		return true
	}
	return slices.Contains(spec.SpecCalls, SpecCallPatternText(packageName+"."+function)) || slices.Contains(spec.SpecCalls, SpecCallPatternText(packageName+".*"))
}

// chainCallFunction returns the function of prgrm that call names, when
// spec lists it.
func chainCallFunction(prgrm *ast.CXProgram, spec Spec, call Call) (*ast.CXFunction, *Refusal) {
	packageText, functionText, problem := callFunctionSplit(call.CallFunction)
	if problem != nil {
		return nil, problem
	}
	if !callListed(spec, packageText, functionText) {
		return nil, refusalNew(RefusalCodeCallNotListed, "call %s: the chain spec does not list %s.%s", call.CallFunction, packageText, functionText)
	}
	packageName, packageFound := prgrm.CXProgramNameFind(packageText)
	functionName, functionFound := prgrm.CXProgramNameFind(functionText)
	if !packageFound || !functionFound {
		return nil, refusalNew(RefusalCodeCall, "call %s: no such function in the state", call.CallFunction)
	}
	// The Select methods would set the current package and function, which
	// are in the image, so the lookup leaves them alone.
	packageIndex, found := prgrm.Packages[packageName]
	if !found {
		return nil, refusalNew(RefusalCodeCall, "call %s: no such package in the state", call.CallFunction)
	}
	pkg, err := prgrm.PackageFromArrayGet(packageIndex)
	if err != nil {
		return nil, refusalNew(RefusalCodeCall, "call %s: %v", call.CallFunction, err)
	}
	functionGid, found := pkg.Functions[functionName]
	if !found {
		return nil, refusalNew(RefusalCodeCall, "call %s: no such function in the state", call.CallFunction)
	}
	return prgrm.CxIrState.CXFunctionMng.CXFunctionGet(functionGid), nil
}

// chainCallInputs returns the bytes of each argument of call as the frame
// of fn holds it. A str argument is allocated on the heap, so the heap must
// be sized first. Only atomic types are taken.
// GCREACH: allocates the str arguments, see docs/GarbageCollector.md.
func chainCallInputs(prgrm *ast.CXProgram, fn *ast.CXFunction, call Call) ([][]byte, *Refusal) {
	fnInputs := fn.InputsGet(prgrm)
	if len(fnInputs) != len(call.CallArguments) {
		return nil, refusalNew(RefusalCodeCall, "call %s: %d arguments, the function takes %d", call.CallFunction, len(call.CallArguments), len(fnInputs))
	}
	inputs := make([][]byte, len(fnInputs))
	for index, inputIndex := range fnInputs {
		typeSignature := prgrm.CXTypeSignatureFromArrayGet(inputIndex)
		argument := call.CallArguments[index]
		code, atomic := chainCallInputType(prgrm, typeSignature)
		if !atomic {
			return nil, refusalNew(RefusalCodeCall, "call %s: argument %d is not of an atomic type", call.CallFunction, index+1)
		}
		input := make([]byte, code.Size())
		var err error
		// strconv reads Go text, so the argument leaves its type here.
		argumentGo := string(argument)
		switch code {
		case valuetypes.BOOL:
			var argumentBool bool
			argumentBool, err = strconv.ParseBool(argumentGo)
			valuetypes.BoolWrite(input, 0, argumentBool)
		case valuetypes.I8, valuetypes.I16, valuetypes.I32, valuetypes.I64:
			var argumentInteger int64
			argumentInteger, err = strconv.ParseInt(argumentGo, 10, int(code.Size())*8)
			chainCallIntegerWrite(input, uint64(argumentInteger))
		case valuetypes.UI8, valuetypes.UI16, valuetypes.UI32, valuetypes.UI64:
			var argumentUnsigned uint64
			argumentUnsigned, err = strconv.ParseUint(argumentGo, 10, int(code.Size())*8)
			chainCallIntegerWrite(input, argumentUnsigned)
		case valuetypes.F32:
			var argumentFloat float64
			argumentFloat, err = strconv.ParseFloat(argumentGo, 32)
			valuetypes.F32Write(input, 0, float32(argumentFloat))
		case valuetypes.F64:
			var argumentFloat float64
			argumentFloat, err = strconv.ParseFloat(argumentGo, 64)
			valuetypes.F64Write(input, 0, argumentFloat)
		case valuetypes.STR:
			valuetypes.PtrWrite(input, 0, ast.StrAllocate(prgrm, valuetypes.StrText(argument)))
		default:
			return nil, refusalNew(RefusalCodeCall, "call %s: argument %d has type %s, which a call cannot give", call.CallFunction, index+1, code.TypeName())
		}
		if err != nil {
			return nil, refusalNew(RefusalCodeCall, "call %s: argument %d %q is not a %s", call.CallFunction, index+1, argument, code.TypeName())
		}
		inputs[index] = input
	}
	return inputs, nil
}

// chainCallInputType returns the atomic type of a parameter, and false
// when it is not atomic. A str parameter still has the type signature of
// its CXArgument.
func chainCallInputType(prgrm *ast.CXProgram, typeSignature *ast.CXTypeSignature) (valuetypes.Code, bool) {
	switch typeSignature.Type {
	case ast.TypeAtomic:
		return valuetypes.Code(typeSignature.Meta), true
	case ast.TypeCXArgumentDeprecate:
		arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(typeSignature.Meta))
		basic := len(arg.DeclarationSpecifiers) == 0 || (len(arg.DeclarationSpecifiers) == 1 && arg.DeclarationSpecifiers[0] == opcodetable.DeclarationBasic)
		if arg.Type == valuetypes.STR && basic && !arg.SliceTyped() && len(arg.Lengths) == 0 && len(arg.DereferenceOperations) == 0 {
			return valuetypes.STR, true
		}
	}
	return valuetypes.UNUSED, false
}

// chainCallIntegerWrite writes the low len(input) bytes of integerBits to
// input, little endian, as the integer types sit in memory.
func chainCallIntegerWrite(input []byte, integerBits uint64) {
	for index := range input {
		input[index] = byte(integerBits >> (8 * index))
	}
}
