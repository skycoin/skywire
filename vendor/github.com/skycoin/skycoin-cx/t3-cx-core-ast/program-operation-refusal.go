package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// CXProgramOperationRefused returns the lowest library opcode that prgrm
// uses and its run does not enable, and 0 when there is none. Every way to
// run a program checks it, core.ExecutorRun, execute.RunCompiled and
// lower.Program, so no executor runs a refused program (decision D119).
func (prgrm *CXProgram) CXProgramOperationRefused() int {
	refused := 0
	for index := 0; index < prgrm.CXProgramFunctionSlotCount(); index++ {
		fn := prgrm.CXProgramFunctionSlotLive(index)
		if fn == nil {
			continue
		}
		code := fn.Opcode
		if function := ExtensionFunctionOf(code); function != nil {
			if !extensionFunctionEnabled(function) && (refused == 0 || code < refused) {
				refused = code
			}
			continue
		}
		library := opcodetable.OpcodeLibraryOf(code)
		if code == 0 || library == 0 || prgrm.ProgramOperationsEnabled.OpcodeSetContains(code) {
			continue
		}
		// A seeded source draws the same numbers on every run (chain mode).
		if library == opcodetable.LibraryCodeRandom && prgrm.ProgramRandomSource != nil {
			continue
		}
		if refused == 0 || code < refused {
			refused = code
		}
	}
	return refused
}

// CXProgramOperationRefusalLine is the line a program refused for opcode
// code prints, the runtime error CX_RUNTIME_LIBRARY_DISABLED without a
// source position. It names the library when the run enables nothing of it,
// and the operation otherwise.
func (prgrm *CXProgram) CXProgramOperationRefusalLine(code int) valuetypes.RuntimeErrorLineText {
	if function := ExtensionFunctionOf(code); function != nil {
		return valuetypes.RuntimeErrorLineText("error: " + string(ErrorString(valuetypes.CXRuntimeLibraryDisabled)) + ", " + string(extensionLibraryDisabledText(function.ExtensionFunctionLibrary)))
	}
	library := opcodetable.OpcodeLibraryOf(code)
	description := RuntimeLibraryDisabledText(library)
	if prgrm.ProgramOperationsEnabled.OpcodeSetLibraryAny(library) {
		operationName := opcodetable.LibraryOperationName(code)
		description = RuntimeErrorDescriptionText("operation " + operationName + " is not enabled, enable it with --enable=" + operationName)
	}
	return valuetypes.RuntimeErrorLineText("error: " + string(ErrorString(valuetypes.CXRuntimeLibraryDisabled)) + ", " + string(description))
}
