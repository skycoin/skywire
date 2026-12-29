package lower

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap. Lowering reads the slice types and
	// emits the vm heap opcodes, and allocates nothing, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// lengthKind is what len reads, as OpSliceLen tells it from the type of its
// input.
type lengthKind int

const (
	lengthKindRefused lengthKind = iota
	lengthKindSlice
	lengthKindStr
	lengthKindConstant
)

// sliceLength lowers len. The length of an array is a constant of its type,
// that of a slice or a str is read from its object.
func (s *state) sliceLength(code []ir.Instr, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex) ([]ir.Instr, ReasonCode) {
	if len(inputs) != 1 || len(outputs) != 1 {
		return code, ReasonOperandCount
	}
	prgrm := s.stateProgram
	signature := prgrm.CXTypeSignatureFromArrayGet(inputs[0])
	kind, constant := lengthKindRefused, valuetypes.Pointer(0)
	switch signature.Type {
	case ast.TypeCXArgumentDeprecate:
		kind, constant = lengthKindOfElement(prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(signature.Meta)).AssignmentElementGet(prgrm))
	case ast.TypeArrayAtomic:
		details := prgrm.CXTypeSignatureArrayFromArrayGet(signature.Meta)
		if len(details.Indexes) < len(details.Lengths) {
			kind, constant = lengthKindConstant, details.Lengths[len(details.Indexes)]
		}
	case ast.TypeSliceAtomic:
		kind = lengthKindSlice
	case ast.TypePointerSliceAtomic:
		if signature.Deref {
			kind = lengthKindSlice
		}
	case ast.TypeStruct, ast.TypePointerStruct:
		if fields := prgrm.CXTypeSignatureStructFromArrayGet(signature.Meta).Fields; len(fields) > 0 {
			kind, constant = lengthKindOfElement(prgrm.CXArgFromArrayGet(fields[len(fields)-1]).AssignmentElementGet(prgrm))
		}
	}
	if kind == lengthKindRefused || constant > valuetypes.Pointer(valuetypes.MaxInt32) {
		return code, ReasonOperandNotScalar
	}

	in := ir.Instr{InstrOpcode: ir.OpcodeI32Constant, InstrM: uint32(constant)}
	if kind != lengthKindConstant {
		in.InstrOpcode = ir.OpcodeStrLength
		if kind == lengthKindSlice {
			in.InstrOpcode = ir.OpcodeSliceLength
			s.stateHeapUsed = true
		}
		var p place
		var reason ReasonCode
		if code, p, reason = s.placeOf(code, inputs[0]); reason != ReasonNone {
			return code, reason
		}
		p.placeSizeBytes = machinePointerSizeBytes
		var placeOperand operand
		if code, placeOperand, reason = s.placeRead(code, p); reason != ReasonNone {
			return code, reason
		}
		operandSet(s.stateProgram, &in, 0, placeOperand)
	}
	code, destination, store, reason := s.writeBegin(code, outputs[0], 4)
	if reason != ReasonNone {
		return code, reason
	}
	operandSet(s.stateProgram, &in, 2, destination)
	return writeEnd(append(code, in), store), ReasonNone
}

// lengthKindOfElement is how OpSliceLen measures elt, an argument after
// AssignmentElementGet.
func lengthKindOfElement(elt *ast.CXArgument) (lengthKind, valuetypes.Pointer) {
	switch {
	case elt.SliceTyped():
		return lengthKindSlice, 0
	case (elt.PointerTargetType == valuetypes.STR || elt.Type == valuetypes.STR) && elt.Lengths == nil:
		return lengthKindStr, 0
	case len(elt.Indexes) < len(elt.Lengths):
		return lengthKindConstant, elt.Lengths[len(elt.Indexes)]
	}
	return lengthKindRefused, 0
}

// sliceAppendType returns the element type of the first input or the
// output of append, and whether it is a slice, as OpSliceAppend reads them.
// The first input takes its type from the argument and the output from its
// element. It returns false for a type OpSliceAppend faults on.
func (s *state) sliceAppendType(signatureIndex ast.CXTypeSignatureIndex, output bool) (valuetypes.Code, bool, bool) {
	prgrm := s.stateProgram
	signature := prgrm.CXTypeSignatureFromArrayGet(signatureIndex)
	switch signature.Type {
	case ast.TypeCXArgumentDeprecate:
		arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(signature.Meta))
		element := arg.AssignmentElementGet(prgrm)
		if output {
			arg = element
		}
		return elementTypeOf(arg), element.SliceTyped(), true
	case ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		return valuetypes.Code(prgrm.CXTypeSignatureArrayFromArrayGet(signature.Meta).Meta), true, true
	case ast.TypeStruct, ast.TypePointerStruct:
		fields := prgrm.CXTypeSignatureStructFromArrayGet(signature.Meta).Fields
		if len(fields) == 0 {
			return valuetypes.STRUCT, false, true
		}
		field := prgrm.CXArgFromArrayGet(fields[len(fields)-1]).AssignmentElementGet(prgrm)
		return elementTypeOf(field), field.SliceTyped(), true
	}
	return 0, false, false
}

// elementTypeOf is the type of arg, or its target type for a pointer.
func elementTypeOf(arg *ast.CXArgument) valuetypes.Code {
	if arg.Type == valuetypes.POINTER {
		return arg.PointerTargetType
	}
	return arg.Type
}

// sliceAppend lowers append. The type checks OpSliceAppend makes on every
// call are made here, and a program that would fail them stays on the old
// loop, which raises the error. The elements are copied to one block of
// scratch when there are several.
func (s *state) sliceAppend(code []ir.Instr, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex) ([]ir.Instr, ReasonCode) {
	if len(inputs) < 2 || len(outputs) != 1 {
		return code, ReasonOperandCount
	}
	prgrm := s.stateProgram
	inputType, inputSlice, known := s.sliceAppendType(inputs[0], false)
	outputType, outputSlice, outputKnown := s.sliceAppendType(outputs[0], true)
	if !known || !outputKnown || !inputSlice || !outputSlice || inputType != outputType {
		return code, ReasonOperandNotScalar
	}
	for _, signatureIndex := range inputs[1:] {
		signature := prgrm.CXTypeSignatureFromArrayGet(signatureIndex)
		var elementType valuetypes.Code
		if signature.Type == ast.TypeCXArgumentDeprecate {
			elementType = elementTypeOf(prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(signature.Meta)))
		} else {
			elementType = signature.TypeGet(prgrm)
		}
		if elementType != inputType {
			return code, ReasonOperandNotScalar
		}
		if ast.CXTypeSignaturePassBy(prgrm, signature) == opcodetable.PassByReference {
			return code, ReasonOperandByReference
		}
	}
	elementSizeBytes := pointerToUint32(s.stateProgram, ast.DerefSizeSliceGet(prgrm, prgrm.CXTypeSignatureFromArrayGet(inputs[0])))
	if elementSizeBytes == 0 {
		return code, ReasonOperandNotScalar
	}
	s.stateHeapUsed = true

	code, slice, reason := s.placeOf(code, inputs[0])
	if reason != ReasonNone {
		return code, reason
	}
	slice.placeSizeBytes = machinePointerSizeBytes
	var input operand
	if code, input, reason = s.placeRead(code, slice); reason != ReasonNone {
		return code, reason
	}
	count := uint32(len(inputs) - 1)
	var elements operand
	for i, signatureIndex := range inputs[1:] {
		var p place
		if code, p, reason = s.placeOf(code, signatureIndex); reason != ReasonNone {
			return code, reason
		}
		p.placeSizeBytes = elementSizeBytes
		var placeOperand operand
		if code, placeOperand, reason = s.placeRead(code, p); reason != ReasonNone {
			return code, reason
		}
		if count == 1 {
			elements = placeOperand
			break
		}
		if i == 0 {
			elements = operand{operandOffset: s.scratch(count * elementSizeBytes), operandSizeBytes: count * elementSizeBytes}
		}
		move := ir.Instr{InstrOpcode: ir.OpcodeMove, InstrN: elementSizeBytes, InstrC: elements.operandOffset + uint32(i)*elementSizeBytes}
		operandSet(s.stateProgram, &move, 0, placeOperand)
		code = append(code, move)
	}
	code, destination, store, reason := s.writeBegin(code, outputs[0], machinePointerSizeBytes)
	if reason != ReasonNone {
		return code, reason
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeSliceAppend, InstrN: elementSizeBytes, InstrM: count}
	operandSet(s.stateProgram, &in, 0, input)
	operandSet(s.stateProgram, &in, 1, elements)
	operandSet(s.stateProgram, &in, 2, destination)
	code = writeEnd(append(code, in), store)
	return append(code, ir.Instr{InstrOpcode: ir.OpcodeHeapCollect}), ReasonNone
}

// sliceFieldIndexed reports whether operations, the rest of the dereferences
// of arg, are the pointer and then the array step the compiler gives the last
// index of a slice field, whose length 0 marks the slice.
func (s *state) sliceFieldIndexed(arg *ast.CXArgument, operations []int, indexCount int) bool {
	return len(operations) == 2 && operations[0] == opcodetable.DerefPointer && operations[1] == opcodetable.DerefArray &&
		indexCount < len(arg.Indexes) && indexCount == len(arg.Lengths)-1 && arg.Lengths[indexCount] == 0 &&
		arg.SliceTyped() && len(arg.Fields) == 0
}
