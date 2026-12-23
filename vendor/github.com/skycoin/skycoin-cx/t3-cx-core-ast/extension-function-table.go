package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// The functions of a Go module that binds a library for CX, which the module
// registers through t4-cx-runtime-extension before cx runs. A registered
// function is called by name as a built-in is. The opcode switch runs the
// built-ins first and a number it does not handle falls through to this table.

// ExtensionFunctionCodeFirst is the opcode number of the first registered
// function, above every opcode of the opcode table. A registered number
// lasts for the process, so a serialized program that calls one runs only on
// a cx that registers the same functions in the same order.
const ExtensionFunctionCodeFirst = 1 << 16

// ExtensionFunctions holds the registered functions, function code minus
// ExtensionFunctionCodeFirst. Registration happens before any program
// compiles, and nothing writes it after.
// VIOLATION: state outside State. Owner: t3-cx-core-ast; the registered functions belong to the process.
var ExtensionFunctions []ExtensionFunction

// ExtensionLibraries holds the registered libraries. cx sets
// ExtensionLibraryEnabled from --enable and --disable before a run.
// VIOLATION: state outside State. Owner: t3-cx-core-ast; the registered libraries belong to the process.
var ExtensionLibraries []ExtensionLibrary

// ExtensionPackageRegisters add the CX packages and structs of the registered
// libraries to a new program, after the built-in packages.
// VIOLATION: state outside State. Owner: t3-cx-core-ast; the registered packages belong to the process.
var ExtensionPackageRegisters []func(prgrm *CXProgram)

// ExtensionRunEnds run after each run of a program that took the turn of the
// registered functions, so a library with one state for the process gives back
// what the program left open.
// VIOLATION: state outside State. Owner: t3-cx-core-ast; the registered libraries belong to the process.
var ExtensionRunEnds []func()

// ExtensionProgramRunEnds run after each run of a program that calls a
// registered function, with that program, so a library gives back what it left
// open, such as its screen. Programs that run at once call them at once.
// VIOLATION: state outside State. Owner: t3-cx-core-ast; the registered libraries belong to the process.
var ExtensionProgramRunEnds []func(prgrm *CXProgram)

// programExtensionFunctionEnabled reports whether prgrm may call function, which
// needs no library or one --enable named.
func (prgrm *CXProgram) programExtensionFunctionEnabled(function *ExtensionFunction) bool {
	library := function.ExtensionFunctionLibrary
	return library < 0 || library < len(prgrm.ProgramExtensionLibrariesEnabled) && prgrm.ProgramExtensionLibrariesEnabled[library]
}

// extensionNativeFunction makes the native of the registered function code.
func extensionNativeFunction(prgrm *CXProgram, code int, function *ExtensionFunction) *CXNativeFunction {
	return &CXNativeFunction{
		Opcode:  code,
		Inputs:  extensionParameters(prgrm, function.ExtensionFunctionInputs),
		Outputs: extensionParameters(prgrm, function.ExtensionFunctionOutputs),
	}
}

// extensionParameters makes the arguments of a registered signature.
func extensionParameters(prgrm *CXProgram, parameters []ExtensionParameter) []*CXArgument {
	args := make([]*CXArgument, 0, len(parameters))
	for _, parameter := range parameters {
		switch parameter.ExtensionParameterForm {
		case opcodetable.OpcodeParameterFormSlice:
			arg := Slice(parameter.ExtensionParameterType)
			for depth := 1; depth < parameter.ExtensionParameterSliceDepth; depth++ {
				arg.DeclarationSpecifiers = append(arg.DeclarationSpecifiers, opcodetable.DeclarationSlice)
				arg.Lengths = append(arg.Lengths, 0)
			}
			args = append(args, arg)
		case opcodetable.OpcodeParameterFormStruct:
			args = append(args, StructParameterMake(prgrm, parameter.ExtensionParameterStructPackage, parameter.ExtensionParameterStructType, parameter.ExtensionParameterName))
		case opcodetable.OpcodeParameterFormFunction:
			arg := Param(valuetypes.FUNC)
			arg.DeclarationSpecifiers = []int{opcodetable.DeclarationFunc}
			arg.Inputs = prgrm.PointerArgsToCXArgsArrayAdd(extensionParameters(prgrm, parameter.ExtensionParameterFunctionInputs))
			arg.Outputs = prgrm.PointerArgsToCXArgsArrayAdd(extensionParameters(prgrm, parameter.ExtensionParameterFunctionOutputs))
			args = append(args, arg)
		default:
			args = append(args, Param(parameter.ExtensionParameterType))
		}
	}
	return args
}

// extensionCall runs the registered function code on the old loop, the
// fall through of the opcode switch, and reports false when code is not one.
func extensionCall(prgrm *CXProgram, code int, inputs []CXValue, outputs []CXValue) bool {
	function := ExtensionFunctionOf(code)
	if function == nil {
		return false
	}
	if !prgrm.programExtensionFunctionEnabled(function) {
		RuntimeFaultRaise(prgrm, RuntimeExtensionLibraryDisabled{ExtensionFunctionLibrary: function.ExtensionFunctionLibrary})
		return true
	}
	function.ExtensionFunctionRun(prgrm, inputs, outputs)
	return true
}

// ProgramExtensionVmCall runs the vm form of the registered function index on the
// block at block of memory, the vm.ExtensionCallRunner cx gives a machine. It
// reports false when the function has no vm form or its library is not enabled.
func (prgrm *CXProgram) ProgramExtensionVmCall(index uint32, memory []byte, block uint32) bool {
	if int(index) >= len(ExtensionFunctions) {
		return false
	}
	function := &ExtensionFunctions[index]
	if function.ExtensionFunctionVmRun == nil || !prgrm.programExtensionFunctionEnabled(function) {
		return false
	}
	function.ExtensionFunctionVmRun(memory, block)
	return true
}

func extensionLibraryDisabledText(library int) RuntimeErrorDescriptionText {
	libraryName := string(ExtensionLibraries[library].ExtensionLibraryName)
	return RuntimeErrorDescriptionText("library " + libraryName + " is not enabled, enable it with --enable=" + libraryName)
}
