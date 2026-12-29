package lower

import (
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap. Lowering reads the signatures of the
	// functions and emits no allocation.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// functionValueCall lowers f(x) for a function value f, the first input of
// cxAtomicOp, as call lowers a call of a function: OpcodeCallFrame zeroes the
// inputs and outputs, OpcodeCallArg copies x, OpcodeFunctionValueCall calls
// the function f holds and OpcodeCallResult copies the results
// (skycoin-cx#895). The slots are those every function of the type of f has,
// so a program whose functions of that type place them apart does not lower.
func (s *state) functionValueCall(code []ir.Instr, cxAtomicOp *ast.CXAtomicOperator, operator *ast.CXFunction) ([]ir.Instr, ReasonCode) {
	if !s.stateOldLoopOperatorsAllowed {
		return code, ReasonFunctionValueCallImage
	}
	prgrm := s.stateProgram
	inputs := cxAtomicOp.InputsGet(prgrm)
	outputs := cxAtomicOp.OutputsGet(prgrm)
	inputSlots, outputSlots, parameterBytes, reason := s.functionValueSlots(operator)
	if reason != ReasonNone {
		return code, reason
	}
	if len(inputs) != len(inputSlots)+1 || len(outputs) > len(outputSlots) {
		return code, ReasonOperandCount
	}
	code, functionSlot, reason := s.read(code, inputs[0])
	if reason != ReasonNone {
		return code, reason
	}
	code = append(code, ir.Instr{InstrOpcode: ir.OpcodeCallFrame, InstrN: parameterBytes})
	for i, signatureIndex := range inputs[1:] {
		if code, reason = s.callArgument(code, signatureIndex, inputSlots[i]); reason != ReasonNone {
			return code, reason
		}
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeFunctionValueCall, InstrN: parameterBytes}
	operandSet(s.stateProgram, &in, 0, functionSlot)
	code = append(code, in)
	return s.callResults(code, outputs, outputSlots[:len(outputs)])
}

// functionValueSlots returns the input and output slots of the functions of
// prgrm that a value of the function type of operator, an
// OpFunctionValueCall, can call, and the bytes up to the end of the last
// one. Every such function must place them alike, else the call does not
// lower. With no such function a value can only be nil, and the slots
// follow one another.
func (s *state) functionValueSlots(operator *ast.CXFunction) ([]ir.Slot, []ir.Slot, uint32, ReasonCode) {
	prgrm := s.stateProgram
	typeInputs := operator.InputsGet(prgrm)[1:]
	typeOutputs := operator.OutputsGet(prgrm)
	var inputSlots, outputSlots []ir.Slot
	found := false
	for index := 0; index < prgrm.CXProgramFunctionSlotCount(); index++ {
		fn := prgrm.CXProgramFunctionSlotLive(index)
		if fn == nil || fn.BuiltIn() || !functionValueSignatureSame(prgrm, fn.InputsGet(prgrm), typeInputs) || !functionValueSignatureSame(prgrm, fn.OutputsGet(prgrm), typeOutputs) {
			continue
		}
		frameSizeBytes := pointerToUint32(s.stateProgram, fn.FrameSizeBytes)
		functionInputs, reason := s.functionValueParameterSlots(fn.InputsGet(prgrm), frameSizeBytes)
		if reason != ReasonNone {
			return nil, nil, 0, reason
		}
		functionOutputs, reason := s.functionValueParameterSlots(fn.OutputsGet(prgrm), frameSizeBytes)
		if reason != ReasonNone {
			return nil, nil, 0, reason
		}
		if found && (!slotsSame(functionInputs, inputSlots) || !slotsSame(functionOutputs, outputSlots)) {
			return nil, nil, 0, ReasonCalleeLayout
		}
		inputSlots, outputSlots, found = functionInputs, functionOutputs, true
	}
	if !found {
		inputSlots, outputSlots = functionValueSlotsSequential(prgrm, typeInputs, typeOutputs)
	}
	var parameterBytes uint32
	for _, slot := range append(append([]ir.Slot(nil), inputSlots...), outputSlots...) {
		parameterBytes = max(parameterBytes, slot.SlotOffset+slot.SlotSizeBytes)
	}
	return inputSlots, outputSlots, parameterBytes, ReasonNone
}

// functionValueParameterSlots returns the slots of parameters in a frame of
// frameSizeBytes.
func (s *state) functionValueParameterSlots(parameters []ast.CXTypeSignatureIndex, frameSizeBytes uint32) ([]ir.Slot, ReasonCode) {
	slots := make([]ir.Slot, len(parameters))
	for i, parameter := range parameters {
		slot, reason := s.slot(parameter, frameSizeBytes)
		if reason != ReasonNone {
			return nil, ReasonCalleeLayout
		}
		slots[i] = slot
	}
	return slots, ReasonNone
}

// functionValueSlotsSequential places the inputs and then the outputs of a
// function type one after another from offset 0.
func functionValueSlotsSequential(prgrm *ast.CXProgram, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex) ([]ir.Slot, []ir.Slot) {
	var offset uint32
	place := func(parameters []ast.CXTypeSignatureIndex) []ir.Slot {
		slots := make([]ir.Slot, len(parameters))
		for i, parameter := range parameters {
			sizeBytes := pointerToUint32(prgrm, prgrm.CXTypeSignatureFromArrayGet(parameter).SizeGet(prgrm, true))
			slots[i] = ir.Slot{SlotOffset: offset, SlotSizeBytes: sizeBytes}
			offset += sizeBytes
		}
		return slots
	}
	inputSlots := place(inputs)
	return inputSlots, place(outputs)
}

// functionValueSignatureSame reports parameters of the same types, which
// TypesCheck compares as text.
func functionValueSignatureSame(prgrm *ast.CXProgram, parameters []ast.CXTypeSignatureIndex, typeParameters []ast.CXTypeSignatureIndex) bool {
	if len(parameters) != len(typeParameters) {
		return false
	}
	for i := range parameters {
		if ast.FormattedTypeGet(prgrm, prgrm.CXTypeSignatureFromArrayGet(parameters[i])) != ast.FormattedTypeGet(prgrm, prgrm.CXTypeSignatureFromArrayGet(typeParameters[i])) {
			return false
		}
	}
	return true
}

func slotsSame(slots []ir.Slot, others []ir.Slot) bool {
	if len(slots) != len(others) {
		return false
	}
	for i := range slots {
		if slots[i] != others[i] {
			return false
		}
	}
	return true
}
