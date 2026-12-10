package interpreter

import (
	"errors"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. RunFunctionCall runs the
	// old loop, which allocates and ticks the GC, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// RunFunctionCall runs the function gid names as a whole run, as RunCompiled
// runs main, with inputs written to its frame. *init does not run again, so
// a deserialized program keeps its globals and heap. The caller sizes the
// heap with RunPrepare before it allocates the inputs, such as a str.
func RunFunctionCall(cxprogram *ast.CXProgram, gid ast.CXFunctionGid, inputs [][]byte) error {
	if code := cxprogram.CXProgramOperationRefused(); code != 0 {
		return errors.New(string(cxprogram.CXProgramOperationRefusalLine(code)))
	}
	RunPrepare(cxprogram)
	fn := cxprogram.CxIrState.CXFunctionMng.CXFunctionGet(gid)
	fnInputs := fn.InputsGet(cxprogram)
	if len(inputs) != len(fnInputs) {
		return errors.New("the call gives a different number of arguments than the function takes")
	}
	call := CallMake(cxprogram, gid)
	call.FramePointer = cxprogram.Stack.Pointer
	clear(cxprogram.Memory[call.FramePointer : call.FramePointer+fn.FrameSizeBytes])
	cxprogram.CallStackTop = 0
	cxprogram.CallStack[0] = call
	cxprogram.Stack.Pointer += fn.FrameSizeBytes
	for index, input := range inputs {
		typeSignature := cxprogram.CXTypeSignatureFromArrayGet(fnInputs[index])
		valuetypes.SliceByteWrite(cxprogram.Memory, ast.FinalOffsetGet(cxprogram, call.FramePointer, nil, typeSignature), input)
	}
	cxprogram.ProgramHalted = false
	if err := RunCxAst(cxprogram, true, 0, valuetypes.InvalidPointer); err != nil {
		return err
	}
	// The call stack of a runtime error stays for the printer.
	if cxprogram.RuntimeFaultRaised() {
		return nil
	}
	cxprogram.ProgramHalted = false
	cxprogram.CallStackTop = 0
	cxprogram.CallStack[0] = ast.CXCall{}
	return nil
}
