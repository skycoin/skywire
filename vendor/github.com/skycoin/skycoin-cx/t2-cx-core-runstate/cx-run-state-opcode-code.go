package runstate

import (
	"strings"

	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// cxRunStateOpcodeCodes is what a run does in each built-in opcode on the old
// loop, and cxRunStateOpcodesShort marks the short commands. An opcode that
// waits only sometimes, as net.Update, sets the wait itself. Read only.
var cxRunStateOpcodeCodes, cxRunStateOpcodesShort = cxRunStateOpcodeCodesMake()

func cxRunStateOpcodeCodesMake() (codes [opcodetable.OpcodeSignatureTableSize]CxRunStateCode, short [opcodetable.OpcodeSignatureTableSize]bool) {
	for opcode := range codes {
		codes[opcode] = CxRunStateCodeInstructionsExecute
	}
	for _, row := range opcodetable.OpcodeLifecycleTable {
		if row.Code <= 0 || row.Code >= len(codes) {
			continue
		}
		codes[row.Code], short[row.Code] = cxRunStateOpcodeCodeOfRow(row.Code, row.BuiltinName)
	}
	return codes, short
}

// cxRunStateOpcodeCodeOfRow returns the state of the opcode with builtinName, and
// whether it is a short command.
func cxRunStateOpcodeCodeOfRow(opcode int, builtinName opcodetable.CXBuiltinName) (code CxRunStateCode, short bool) {
	switch builtinName {
	case "glfw.SwapBuffers":
		return CxRunStateCodeScreenFrameWait, false
	case "cxir.CxProgramImageRun":
		return CxRunStateCodeImageEndWait, false
	case "osproc.RunOutputSplit", "osproc.RunWait":
		return CxRunStateCodeHostAnswerWait, false
	case "read", "os.InputLineRead":
		return CxRunStateCodeInputWait, false
	case "printf":
		return CxRunStateCodeOutputWrittenWait, false
	case "net.ReadyCount", "net.ReadyNext", "net.Clock":
		return CxRunStateCodeHostCommandExecute, true
	}
	if strings.HasSuffix(string(builtinName), ".print") {
		return CxRunStateCodeOutputWrittenWait, false
	}
	switch opcodetable.OpcodeLibraryOf(opcode) {
	case opcodetable.LibraryCodeFile, opcodetable.LibraryCodeNet, opcodetable.LibraryCodeOsproc, opcodetable.LibraryCodeTerminal:
		return CxRunStateCodeHostCommandExecute, false
	case opcodetable.LibraryCodeGraphics, opcodetable.LibraryCodeHostAbi, opcodetable.LibraryCodeClock, opcodetable.LibraryCodeRandom:
		return CxRunStateCodeHostCommandExecute, true
	case opcodetable.LibraryCodeCompiler:
		return CxRunStateCodeImageCompile, false
	}
	return CxRunStateCodeInstructionsExecute, false
}

// cxRunStateOpcodesShown marks the opcodes that CxRunStateOpcodeBegin is for. Read only.
var cxRunStateOpcodesShown = cxRunStateOpcodesShownMake()

func cxRunStateOpcodesShownMake() (shown [opcodetable.OpcodeSignatureTableSize]bool) {
	for opcode, code := range cxRunStateOpcodeCodes {
		shown[opcode] = opcode == opcodetable.OpLibraryCall || code != CxRunStateCodeInstructionsExecute
	}
	return shown
}

// CxRunStateOpcodeShown reports whether opcode on the old loop can have a state of its
// own. The loop asks at every step, so it is one read of a table and inlined.
func CxRunStateOpcodeShown(opcode int) bool {
	return uint(opcode) >= uint(len(cxRunStateOpcodesShown)) || cxRunStateOpcodesShown[opcode]
}

// CxRunStateOpcodeWritten reports whether the state of an opcode of CxRunStateOpcodeShown
// is written, false for a short command that no reader asked for.
func (state *CxRunState) CxRunStateOpcodeWritten(opcode int) bool {
	return uint(opcode) >= uint(len(cxRunStateOpcodesShort)) || !cxRunStateOpcodesShort[opcode] || state.CxRunStateShortCommandsShown()
}

// CxRunStateOpcodeBegin sets what the run does in opcode on the old loop and returns
// what it did before.
func (state *CxRunState) CxRunStateOpcodeBegin(opcode int) CxRunStateCode {
	// A number past the table is a registered Go function.
	code := CxRunStateCodeHostCommandExecute
	switch {
	case opcode == opcodetable.OpLibraryCall:
		code = CxRunStateCodeHostAnswerWait
	case uint(opcode) < uint(len(cxRunStateOpcodeCodes)):
		code = cxRunStateOpcodeCodes[opcode]
	}
	return state.CxRunStateCodeSet(code)
}
