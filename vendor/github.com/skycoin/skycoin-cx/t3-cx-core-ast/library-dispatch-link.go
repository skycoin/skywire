package ast

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// LibraryDispatches holds the switch of each system library this binary
// links, by library number, nil for a library it leaves out. The
// registration of the binary sets it, see opcodes.LibraryLink.
// VIOLATION: state outside State. Owner: t3-cx-core-ast; moves to CXNativeFunctionMng in phase 1.
var LibraryDispatches [opcodetable.LibraryCount]LibraryDispatchFunction

// LibraryLinked reports whether this binary links library.
func LibraryLinked(library int) bool {
	return library > 0 && library < opcodetable.LibraryCount && LibraryDispatches[library] != nil
}

// LibraryFunctionLinked reports whether this binary links library and the
// library defines function.
func LibraryFunctionLinked(library int, function int) bool {
	return LibraryLinked(library) && opcodetable.LibraryFunctionSignatureOf(library, function).LibraryFunctionSignatureDefined
}

// BuiltInName returns the name of the built-in fn calls, the library function
// for constants.OpLibraryCall and the opcode otherwise.
func (fn *CXFunction) BuiltInName() opcodetable.CXBuiltinName {
	if function := ExtensionFunctionOf(fn.Opcode); function != nil {
		return function.ExtensionFunctionName
	}
	if fn.Opcode == opcodetable.OpLibraryCall {
		// A binary that does not link the library, such as a cx build core,
		// has no NativeNames entry for it.
		row, _ := opcodetable.LibraryFunctionLiveByCode(fn.LibraryCode, fn.LibraryFunctionCode)
		return row.BuiltinName
	}
	return opcodetable.OpcodeNameOf(fn.Opcode)
}

// BuiltInNameBytes returns the bytes of BuiltInName without building a
// string, for printing on the run path. The caller must not write to them.
func (fn *CXFunction) BuiltInNameBytes() []byte {
	if function := ExtensionFunctionOf(fn.Opcode); function != nil {
		return function.ExtensionFunctionNameBytes
	}
	if fn.Opcode == opcodetable.OpLibraryCall {
		return opcodetable.LibraryFunctionLiveNameBytes(fn.LibraryCode, fn.LibraryFunctionCode)
	}
	return opcodetable.OpcodeNameBytesOf(fn.Opcode)
}

// libraryCall runs library function fn through the switch of its library
// after the sandbox check, one indexed load and compare.
func libraryCall(prgrm *CXProgram, fn *CXFunction, inputs []CXValue, outputs []CXValue) {
	if !prgrm.ProgramLibrariesEnabled[fn.LibraryCode] {
		RuntimeFaultRaise(prgrm, RuntimeLibraryDisabled{fn.LibraryCode})
		return
	}
	dispatch := LibraryDispatches[fn.LibraryCode]
	if dispatch == nil || !dispatch(prgrm, fn.LibraryFunctionCode, inputs, outputs) {
		RuntimeFaultRaise(prgrm, RuntimeOpcodeUnlinked(opcodetable.OpLibraryCall))
	}
}

// FunctionValueCall reports the native of f(x) for a function value f,
// whose NameGid is the name of f, so an error names f (skycoin-cx#895).
func (fn *CXFunction) FunctionValueCall() bool {
	return fn.Opcode == opcodetable.OpFunctionValueCall && fn.NameGid != stringpool.StringGidNil
}
