package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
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

// ExtensionVmFunction is the vm form of a registered function that takes and
// returns only scalars. It reads its inputs and then writes its outputs in
// memory from block, packed in order, as the vm forms of the libraries do.
type ExtensionVmFunction func(memory []byte, block uint32)

// ExtensionParameter is one input or output of a registered function, an
// atomic type, a slice of one, or a struct of a registered package.
type ExtensionParameter struct {
	ExtensionParameterForm          opcodetable.OpcodeParameterForm
	ExtensionParameterType          valuetypes.Code
	ExtensionParameterStructPackage syspackages.PackageName
	ExtensionParameterStructType    opcodetable.CXStructName
	ExtensionParameterName          opcodetable.CXParameterName
}

// ExtensionFunction is one registered function. ExtensionFunctionLibrary is
// the row of ExtensionLibraries that gates it, -1 for none.
type ExtensionFunction struct {
	ExtensionFunctionName      opcodetable.CXBuiltinName
	ExtensionFunctionNameBytes []byte
	ExtensionFunctionLibrary   int
	ExtensionFunctionInputs    []ExtensionParameter
	ExtensionFunctionOutputs   []ExtensionParameter
	ExtensionFunctionRun       OpcodeGoFunction
	ExtensionFunctionVmRun     ExtensionVmFunction
}

// ExtensionLibrary is a library of registered functions that reach the host,
// so a run calls them only when --enable names it.
type ExtensionLibrary struct {
	ExtensionLibraryName    syspackages.PackageLibraryName
	ExtensionLibraryEnabled bool
}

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

// ExtensionRunEnds run after each program run of cx, so a library gives back
// what a program left open, such as a terminal screen.
// VIOLATION: state outside State. Owner: t3-cx-core-ast; the registered libraries belong to the process.
var ExtensionRunEnds []func()

// ExtensionFunctionOf returns the registered function code names, nil when
// code is not one.
func ExtensionFunctionOf(code int) *ExtensionFunction {
	index := code - ExtensionFunctionCodeFirst
	if index < 0 || index >= len(ExtensionFunctions) {
		return nil
	}
	return &ExtensionFunctions[index]
}

// ExtensionLibraryByName returns the row of the registered library named
// libraryName in ExtensionLibraries, -1 when none is.
func ExtensionLibraryByName(libraryName syspackages.PackageLibraryName) int {
	for index := range ExtensionLibraries {
		if ExtensionLibraries[index].ExtensionLibraryName == libraryName {
			return index
		}
	}
	return -1
}

// extensionFunctionEnabled reports whether a run may call function, which
// needs no library or one --enable named.
func extensionFunctionEnabled(function *ExtensionFunction) bool {
	return function.ExtensionFunctionLibrary < 0 || ExtensionLibraries[function.ExtensionFunctionLibrary].ExtensionLibraryEnabled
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
			args = append(args, Slice(parameter.ExtensionParameterType))
		case opcodetable.OpcodeParameterFormStruct:
			args = append(args, StructParameterMake(prgrm, parameter.ExtensionParameterStructPackage, parameter.ExtensionParameterStructType, parameter.ExtensionParameterName))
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
	if !extensionFunctionEnabled(function) {
		RuntimeFaultRaise(prgrm, RuntimeExtensionLibraryDisabled{ExtensionFunctionLibrary: function.ExtensionFunctionLibrary})
		return true
	}
	function.ExtensionFunctionRun(prgrm, inputs, outputs)
	return true
}

// ExtensionVmCall runs the vm form of the registered function index on the
// block at block of memory, the vm.ExtensionCallRunner cx gives a machine. It
// reports false when the function has no vm form or its library is not enabled.
func ExtensionVmCall(index uint32, memory []byte, block uint32) bool {
	if int(index) >= len(ExtensionFunctions) {
		return false
	}
	function := &ExtensionFunctions[index]
	if function.ExtensionFunctionVmRun == nil || !extensionFunctionEnabled(function) {
		return false
	}
	function.ExtensionFunctionVmRun(memory, block)
	return true
}

// RuntimeExtensionLibraryDisabled is the panic value of a call into a
// registered library the run did not enable, its row of ExtensionLibraries.
type RuntimeExtensionLibraryDisabled struct {
	ExtensionFunctionLibrary int
}

func (disabled RuntimeExtensionLibraryDisabled) Error() string {
	return string(extensionLibraryDisabledText(disabled.ExtensionFunctionLibrary))
}

func extensionLibraryDisabledText(library int) RuntimeErrorDescriptionText {
	libraryName := string(ExtensionLibraries[library].ExtensionLibraryName)
	return RuntimeErrorDescriptionText("library " + libraryName + " is not enabled, enable it with --enable=" + libraryName)
}
