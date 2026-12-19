package ir

// imageCheckOperands checks the operands of the instructions of one
// function against the memory and its frame.
type imageCheckOperands struct {
	memory uint64
	frame  uint64
}

// operandValid reports whether operand field of in, of size bytes, lies in
// the frame or the memory. A scalar operand of at most imageCheckScalarSizeBytes
// bytes needs only its first byte there, as the tail of the machine holds
// the rest.
func (operands imageCheckOperands) operandValid(in *Instr, field int, sizeBytes uint64, scalar bool) bool {
	offset := uint64(in.InstrA)
	switch field {
	case 1:
		offset = uint64(in.InstrB)
	case 2:
		offset = uint64(in.InstrC)
	}
	if in.InstrMode&(InstrModeFrameA<<field) != 0 {
		if scalar {
			return offset < operands.frame
		}
		return offset+sizeBytes <= operands.frame
	}
	if scalar {
		return offset < operands.memory
	}
	return offset+sizeBytes <= operands.memory
}

// scalarsValid reports whether the scalar operands of in that fields marks,
// bit i for operand i, are valid.
func (operands imageCheckOperands) scalarsValid(in *Instr, fields uint8) bool {
	for field := 0; field < 3; field++ {
		if fields&(1<<field) != 0 && !operands.operandValid(in, field, imageCheckScalarSizeBytes, true) {
			return false
		}
	}
	return true
}

// instrValid reports whether every operand in reads or writes is valid.
func (operands imageCheckOperands) instrValid(in *Instr) bool {
	const a, b, c = 0, 1, 2
	const scalarA, scalarB, scalarC = 1 << a, 1 << b, 1 << c
	n, m := uint64(in.InstrN), uint64(in.InstrM)
	switch op := in.InstrOpcode; {
	case op == OpcodeZero:
		return operands.operandValid(in, a, n, false)
	case op == OpcodeMove:
		return operands.operandValid(in, a, n, false) && operands.operandValid(in, c, n, false)
	case op == OpcodeCallArg:
		return operands.operandValid(in, a, n, false)
	case op == OpcodeCallResult:
		return operands.operandValid(in, c, n, false)
	case op == OpcodeTestEqual:
		return operands.operandValid(in, a, n, false) && operands.operandValid(in, b, m, false) && operands.scalarsValid(in, scalarC)
	case op == OpcodeAddressLoad:
		return operands.scalarsValid(in, scalarA) && operands.operandValid(in, c, n, false)
	case op == OpcodeAddressStore:
		return operands.operandValid(in, a, n, false) && operands.scalarsValid(in, scalarC)
	case op == OpcodeJumpIf, op == OpcodePrintValue, op == OpcodePrintStr, op == OpcodeFormatValue, op == OpcodeFormatStr, op == OpcodePrintPlan, op == OpcodeFormatPlan:
		return operands.scalarsValid(in, scalarA)
	case op == OpcodeAddressIndexStatic:
		return operands.scalarsValid(in, scalarB|scalarC)
	case op == OpcodeAddressIndex:
		return operands.scalarsValid(in, scalarA|scalarB|scalarC)
	case op == OpcodeAddressDerefStatic, op == OpcodeAddressDeref, op == OpcodeAddressPointer:
		return operands.scalarsValid(in, scalarA|scalarC)
	case op == OpcodeAddressOf:
		return operands.scalarsValid(in, scalarC)
	case op == OpcodeAddressSliceIndexStatic, op == OpcodeAddressSliceIndex, op == OpcodeSliceAppend:
		return operands.scalarsValid(in, scalarA|scalarB|scalarC)
	case op == OpcodeSliceLength, op == OpcodeStrLength, op == OpcodeStrParseI32, op == OpcodeStrParseI64, op == OpcodeStrParseF64, op == OpcodeSliceOfStr:
		return operands.scalarsValid(in, scalarA|scalarC)
	case op == OpcodeStrEqual, op == OpcodeStrEqualByPointer, op == OpcodeStrOrdering, op == OpcodeTestStrEqual, op == OpcodeStrConcatenation, op == OpcodeStrIndex, op == OpcodeFormatSubstr:
		return operands.scalarsValid(in, scalarA|scalarB|scalarC)
	case op == OpcodeStrOfFormat:
		return operands.scalarsValid(in, scalarC)
	case op == OpcodeTimeUnixNano, op == OpcodeTimeUnixMilli:
		return operands.scalarsValid(in, scalarC)
	case op == OpcodeOsExit:
		return operands.scalarsValid(in, scalarA)
	case op == OpcodeI32Constant:
		return operands.scalarsValid(in, scalarC)
	case op == OpcodeHeapEscapedAllocate:
		return operands.scalarsValid(in, scalarA)
	case op == OpcodeHeapCollect:
		return true
	case op >= OpcodeBoolNot && op < OpcodeCount:
		return operands.scalarsValid(in, scalarA|scalarB|scalarC)
	}
	return true
}
