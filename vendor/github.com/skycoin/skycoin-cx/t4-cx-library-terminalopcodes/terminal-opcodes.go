// Package terminalopcodes holds the old loop form of the terminal library,
// the opcodes of opcodetable.OpcodeGroupTerminal (decision D142). The vm and
// the native runtime run their own forms on the same t0-cx-library-terminal.
package terminalopcodes

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// terminalBufferTypeInvalid is the runtime error of a buffer that is not a
// ui8 array.
type terminalBufferTypeInvalid struct{}

func (terminalBufferTypeInvalid) Error() string {
	return "a terminal buffer must be a ui8 array, such as var buffer [256]ui8"
}

// terminalBufferView returns the bytes of the ui8 array value, in place in
// program memory, or false after it raised the runtime error of a buffer
// that is not a ui8 array.
func terminalBufferView(prgrm *ast.CXProgram, cxValue *ast.CXValue) ([]byte, bool) {
	signature := cxValue.TypeSignature
	if signature.Type != ast.TypeArrayAtomic || signature.TypeGet(prgrm) != valuetypes.UI8 {
		ast.RuntimeFaultRaise(prgrm, terminalBufferTypeInvalid{})
		return nil, false
	}
	return prgrm.Memory[cxValue.Offset : cxValue.Offset+signature.ArraySizeGet(prgrm)], true
}

func OpOsArgCount(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, prgrm.ProgramTerminal.ArgCount())
}

func OpOsArgRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if buffer, valid := terminalBufferView(prgrm, &inputs[1]); valid {
		outputs[0].I32Set(prgrm, prgrm.ProgramTerminal.ArgRead(inputs[0].I32Get(prgrm), buffer))
	}
}

func OpOsInputLineRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if buffer, valid := terminalBufferView(prgrm, &inputs[0]); valid {
		outputs[0].I32Set(prgrm, prgrm.ProgramTerminal.InputLineRead(buffer))
	}
}

func OpOsTerminalSizeGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	columns, rows := prgrm.ProgramTerminal.ScreenSizeGet()
	outputs[0].I32Set(prgrm, columns)
	outputs[1].I32Set(prgrm, rows)
}

func OpOsTerminalClear(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramTerminal.ScreenClear()
}

func OpOsTerminalCursorMove(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramTerminal.ScreenCursorMove(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm))
}

func OpOsTerminalCursorVisibleSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramTerminal.ScreenCursorVisibleSet(inputs[0].BoolGet(prgrm))
}

func OpOsTerminalStyleSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramTerminal.ScreenStyleSet(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm))
}

func OpOsTerminalRawSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, prgrm.ProgramTerminal.ScreenRawSet(inputs[0].BoolGet(prgrm)))
}

func OpOsTerminalKeyRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, prgrm.ProgramTerminal.ScreenKeyRead())
}
