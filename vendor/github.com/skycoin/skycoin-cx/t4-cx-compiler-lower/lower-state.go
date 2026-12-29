package lower

import (
	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. Lowering reads them and emits
	// the vm heap opcodes, whose collector the host runs, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// state is one Program call. stateScratchUsed is the scratch the current
// expression uses, stateFrameSizeBytes the frame of the current function.
type state struct {
	stateProgram              *ast.CXProgram
	stateTable                opcodeTable
	stateStackSizeBytes       uint32
	stateDataStart            uint32
	stateDataEnd              uint32
	stateScratchUsed          uint32
	stateFrameSizeBytes       uint32
	statePrintfCode           int
	statePrintLineCode        int
	stateLengthCode           int
	stateTimeSleepCode        int
	stateSprintfCode          int
	stateStrConcatenationCode int
	stateStrSubstringCode     int
	stateBytesOfStringCode    int
	stateI32StrCode           int
	stateI64StrCode           int
	stateOsprocRunCode        int
	stateHandOff              bool
	stateImage                ir.Image
	stateFiles                map[ast.SourceFileGid]uint32
	stateLocals               []ir.Local
	stateLocalNames           map[ir.ImageNameText]uint32
	stateReadOnly             []ir.Span
	// stateReflectTable is the address of the type table of the reflect
	// library, see reflectTablePlace, and stateReflectTypes the type number
	// of each reflect.CxTypeOfValueGet input (decision D150).
	stateReflectTable uint32
	stateReflectTypes map[ast.CXTypeSignatureIndex]int32
	// stateHeapSizeBytes is the heap the scratch starts after, 0 until a function
	// uses the heap. stateHeapUsed is set when one does.
	stateHeapSizeBytes uint32
	stateHeapUsed      bool
	// stateOldLoopOperatorsAllowed lowers an operator outside the subset that
	// oldLoopOperatorRunnable accepts to OpcodeOldLoopOperatorRun, for a run in
	// this process. stateAtomicOperatorIndex is the operator being lowered and
	// stateExpressionIndex its expression in the function.
	stateOldLoopOperatorsAllowed bool
	stateAtomicOperatorIndex     int
	stateExpressionIndex         int
}

// function lowers fn into stateImage.ImageFuncs[functionIndex].
func (s *state) function(functionIndex uint32, fn *ast.CXFunction) (Failure, bool) {
	s.stateLocals = s.stateLocals[:0]
	failure := Failure{FailureFunction: functionIndex}
	lowered := ir.Func{FuncFrameSizeBytes: pointerToUint32(s.stateProgram, fn.FrameSizeBytes)}
	s.stateFrameSizeBytes = lowered.FuncFrameSizeBytes

	var reason ReasonCode
	if lowered.FuncInputs, reason = s.slots(fn.InputsGet(s.stateProgram), lowered.FuncFrameSizeBytes); reason != ReasonNone {
		failure.FailureReason = ReasonParameterLayout
		return failure, true
	}
	if lowered.FuncOutputs, reason = s.slots(fn.OutputsGet(s.stateProgram), lowered.FuncFrameSizeBytes); reason != ReasonNone {
		failure.FailureReason = ReasonParameterLayout
		return failure, true
	}
	for i, signatureIndex := range fn.InputsGet(s.stateProgram) {
		s.localAdd(signatureIndex, lowered.FuncInputs[i].SlotOffset, lowered.FuncInputs[i].SlotSizeBytes)
	}
	for i, signatureIndex := range fn.OutputsGet(s.stateProgram) {
		s.localAdd(signatureIndex, lowered.FuncOutputs[i].SlotOffset, lowered.FuncOutputs[i].SlotSizeBytes)
	}

	lineCount := fn.ExpressionCount
	if lineCount < 0 || lineCount > len(fn.Expressions) {
		assert.RunInvariantTrue(&s.stateProgram.CxIrState.CxIrStateRunInvariant, false, assert.ViolationText("lower: ExpressionCount outside the expressions of "+s.stateProgram.CXProgramNameText(fn.NameGid)))
	}
	expressionPc := make([]uint32, lineCount+1)
	var code []ir.Instr
	var fixups []jumpFixup
	var lines []ir.Line

	for line := 0; line < lineCount; line++ {
		expressionPc[line] = uint32(len(code))
		failure.FailureExpression = uint32(line)
		s.stateScratchUsed = 0
		expr := &fn.Expressions[line]

		switch expr.Type {
		case ast.CXOperationTypeLine:
			cxLine, err := s.stateProgram.CXLineGet(expr.Index)
			assert.RunInvariantTrue(&s.stateProgram.CxIrState.CxIrStateRunInvariant, err == nil, "lower: CX_LINE index out of range")
			lines = append(lines, ir.Line{
				LinePc:          uint32(len(code)),
				LineFile:        s.file(cxLine.FileName),
				LineSourceIndex: uint32(cxLine.LineSourceIndex),
			})
			continue
		case ast.CXOperationTypeAtomicOperator:
		default:
			failure.FailureReason = ReasonExpressionType
			return failure, true
		}

		cxAtomicOp, err := s.stateProgram.CXAtomicOpGet(expr.Index)
		assert.RunInvariantTrue(&s.stateProgram.CxIrState.CxIrStateRunInvariant, err == nil, "lower: atomic operator index out of range")
		operator := s.stateProgram.CxIrState.CxIrStateFunctionGetOrNil(cxAtomicOp.Callee)

		switch {
		case operator == nil:
			code, reason = s.declaration(code, cxAtomicOp)
		case operator.BuiltIn() && operator.Opcode == opcodetable.OpFunctionValueCall:
			code, reason = s.functionValueCall(code, cxAtomicOp, operator)
		case operator.BuiltIn():
			var fixup jumpFixup
			var jump bool
			s.stateAtomicOperatorIndex, s.stateExpressionIndex = expr.Index, line
			code, fixup, jump, reason, failure.FailureOpcode = s.builtIn(code, line, cxAtomicOp, operator)
			if jump {
				fixups = append(fixups, fixup)
			}
			if reason == ReasonNone && s.stateHandOff && s.opcodePrints(operator.Opcode) {
				code = append(code, ir.Instr{InstrOpcode: ir.OpcodeOutputHandOff})
			}
		default:
			code, reason = s.call(code, cxAtomicOp, operator)
		}
		if reason != ReasonNone {
			failure.FailureReason = reason
			return failure, true
		}
	}

	expressionPc[lineCount] = uint32(len(code))
	code = append(code, ir.Instr{InstrOpcode: ir.OpcodeReturn})

	for _, fixup := range fixups {
		in := &code[fixup.jumpFixupPc]
		in.InstrM = expressionPc[jumpTarget(s.stateProgram, fixup.jumpFixupTrue, lineCount)]
		if fixup.jumpFixupConditional {
			in.InstrN = expressionPc[jumpTarget(s.stateProgram, fixup.jumpFixupFalse, lineCount)]
		}
	}

	lowered.FuncCode = code
	lowered.FuncLineFirst = uint32(len(s.stateImage.ImageLines))
	lowered.FuncLineCount = uint32(len(lines))
	s.localsEnd(&lowered)
	s.stateImage.ImageLines = append(s.stateImage.ImageLines, lines...)
	s.stateImage.ImageFuncs[functionIndex] = lowered
	return Failure{}, false
}

// declaration zeroes a declared variable, as stepDeclarationRun does. It
// always adds the frame pointer, also for an offset outside the stack.
func (s *state) declaration(code []ir.Instr, cxAtomicOp *ast.CXAtomicOperator) ([]ir.Instr, ReasonCode) {
	outputs := cxAtomicOp.OutputsGet(s.stateProgram)
	if len(outputs) == 0 {
		return code, ReasonOperandCount
	}
	signature := s.stateProgram.CXTypeSignatureFromArrayGet(outputs[0])
	var offset valuetypes.Pointer
	switch signature.Type {
	case ast.TypeCXArgumentDeprecate:
		offset = s.stateProgram.CXArgGet(ast.CXArgumentIndex(signature.Meta)).Offset
	case ast.TypeAtomic, ast.TypePointerAtomic, ast.TypeArrayAtomic, ast.TypePointerArrayAtomic,
		ast.TypeSliceAtomic, ast.TypePointerSliceAtomic, ast.TypeStruct, ast.TypePointerStruct:
		offset = signature.Offset
	default:
		return code, ReasonDeclarationType
	}
	if ast.OffsetEscaped(offset) {
		// escapedSize of the old loop gives the object the size its frame slot
		// would have had.
		objectSizeBytes := signature.SizeGet(s.stateProgram, true)
		if signature.Type == ast.TypeCXArgumentDeprecate {
			objectSizeBytes = ast.ArgSizeGet(s.stateProgram, s.stateProgram.CXArgGet(ast.CXArgumentIndex(signature.Meta)))
		}
		s.stateHeapUsed = true
		return append(code,
			ir.Instr{InstrOpcode: ir.OpcodeHeapEscapedAllocate, InstrMode: ir.InstrModeFrameA, InstrA: pointerToUint32(s.stateProgram, ast.OffsetEscapedSlot(offset)), InstrN: pointerToUint32(s.stateProgram, objectSizeBytes)},
			ir.Instr{InstrOpcode: ir.OpcodeHeapCollect}), ReasonNone
	}
	sizeBytes := pointerToUint32(s.stateProgram, signature.SizeGet(s.stateProgram, false))
	if uint64(offset)+uint64(sizeBytes) <= uint64(s.stateFrameSizeBytes) {
		s.localAdd(outputs[0], pointerToUint32(s.stateProgram, offset), sizeBytes)
	}
	return append(code, ir.Instr{
		InstrOpcode: ir.OpcodeZero,
		InstrMode:   ir.InstrModeFrameA,
		InstrA:      pointerToUint32(s.stateProgram, offset),
		InstrN:      sizeBytes,
	}), ReasonNone
}

// builtIn lowers a built-in operator. A jump returns its fixup. The old loop
// computes every operand address before it runs the operator, and so does
// the lowered code.
func (s *state) builtIn(code []ir.Instr, line int, cxAtomicOp *ast.CXAtomicOperator, operator *ast.CXFunction) ([]ir.Instr, jumpFixup, bool, ReasonCode, uint32) {
	inputs := cxAtomicOp.InputsGet(s.stateProgram)
	outputs := cxAtomicOp.OutputsGet(s.stateProgram)
	opcode := operator.Opcode
	noFixup := jumpFixup{}

	switch opcode {
	case opcodetable.OpNop:
		return code, noFixup, false, ReasonNone, 0
	case opcodetable.OpGoto, opcodetable.OpBreak, opcodetable.OpContinue:
		pc := uint32(len(code))
		code = append(code, ir.Instr{InstrOpcode: ir.OpcodeJump})
		return code, jumpFixup{jumpFixupPc: pc, jumpFixupTrue: line + cxAtomicOp.ThenDelta + 1}, true, ReasonNone, 0
	case opcodetable.OpJmp, opcodetable.OpAbsJmp:
		if len(inputs) != 1 {
			return code, noFixup, false, ReasonOperandCount, 0
		}
		code, condition, reason := s.read(code, inputs[0])
		if reason != ReasonNone {
			return code, noFixup, false, reason, 0
		}
		pc := uint32(len(code))
		in := ir.Instr{InstrOpcode: ir.OpcodeJumpIf}
		operandSet(s.stateProgram, &in, 0, condition)
		fixup := jumpFixup{
			jumpFixupPc:          pc,
			jumpFixupTrue:        line + cxAtomicOp.ThenDelta + 1,
			jumpFixupFalse:       line + cxAtomicOp.ElseDelta + 1,
			jumpFixupConditional: true,
		}
		if opcode == opcodetable.OpAbsJmp {
			fixup.jumpFixupTrue = cxAtomicOp.ThenDelta + 1
			fixup.jumpFixupFalse = cxAtomicOp.ElseDelta + 1
		}
		return append(code, in), fixup, true, ReasonNone, 0
	case opcodetable.OpIdentity:
		code, reason := s.identity(code, inputs, outputs)
		return code, noFixup, false, reason, 0
	case opcodetable.OpTest:
		code, reason := s.test(code, inputs)
		return code, noFixup, false, reason, 0
	case s.statePrintLineCode:
		if len(inputs) != 1 || len(outputs) != 0 {
			return code, noFixup, false, ReasonOperandCount, 0
		}
		code, textOperand, reason := s.read(code, inputs[0])
		if reason != ReasonNone {
			return code, noFixup, false, reason, 0
		}
		in := ir.Instr{InstrOpcode: ir.OpcodePrintStr, InstrN: uint32(ir.PrintStrModeLine)}
		operandSet(s.stateProgram, &in, 0, textOperand)
		return append(code, in), noFixup, false, ReasonNone, 0
	case opcodetable.OpcodeOutputFlush:
		return append(code, ir.Instr{InstrOpcode: ir.OpcodeOutputFlush}), noFixup, false, ReasonNone, 0
	case s.statePrintfCode:
		code, reason := s.printf(code, inputs, outputs)
		return code, noFixup, false, reason, 0
	case s.stateSprintfCode:
		code, reason := s.sprintf(code, inputs, outputs)
		return code, noFixup, false, reason, 0
	case s.stateStrConcatenationCode:
		code, reason := s.strConcatenation(code, inputs, outputs)
		return code, noFixup, false, reason, 0
	case s.stateStrSubstringCode:
		code, reason := s.strSubstring(code, inputs, outputs)
		return code, noFixup, false, reason, 0
	case s.stateBytesOfStringCode:
		code, reason := s.sliceOfStr(code, inputs, outputs)
		return code, noFixup, false, reason, 0
	case s.stateI32StrCode:
		code, reason := s.strOfInteger(code, inputs, outputs, valuetypes.I32)
		return code, noFixup, false, reason, 0
	case s.stateI64StrCode:
		code, reason := s.strOfInteger(code, inputs, outputs, valuetypes.I64)
		return code, noFixup, false, reason, 0
	case s.stateLengthCode:
		code, reason := s.sliceLength(code, inputs, outputs)
		return code, noFixup, false, reason, 0
	case opcodetable.OpAppend:
		code, reason := s.sliceAppend(code, inputs, outputs)
		return code, noFixup, false, reason, 0
	case opcodetable.OpLibraryCall:
		// osproc.Run, the one function still called through LibraryCall, runs
		// on the host through MachineProgramRun.
		if operator.LibraryCode != opcodetable.LibraryCodeOsproc || operator.LibraryFunctionCode != s.stateOsprocRunCode || !s.stateProgram.ProgramLibrariesEnabled[opcodetable.LibraryCodeOsproc] {
			return code, noFixup, false, ReasonLibraryFunctionOutsideSubset, 0
		}
		code, reason := s.libraryCall(code, cxAtomicOp, operator, ir.Instr{InstrOpcode: ir.OpcodeOsprocRun})
		return code, noFixup, false, reason, 0
	}
	if s.oldLoopOperatorRunnable(opcode) {
		if opcodetable.OpcodeLibraryOf(opcode) == opcodetable.LibraryCodeRandom {
			if lowered, direct := s.randomNumber(code, opcode, inputs, outputs); direct {
				return lowered, noFixup, false, ReasonNone, 0
			}
		}
		if opcode == s.stateTimeSleepCode {
			if lowered, direct := s.timeSleep(code, inputs); direct {
				return lowered, noFixup, false, ReasonNone, 0
			}
		}
		return s.oldLoopOperatorRun(code), noFixup, false, ReasonNone, 0
	}
	if function := ast.ExtensionFunctionOf(opcode); function != nil {
		// A registered function runs on vm only through its vm form.
		if function.ExtensionFunctionVmRun == nil {
			return code, noFixup, false, ReasonOpcodeOutsideSubset, uint32(opcode)
		}
		code, reason := s.libraryCall(code, cxAtomicOp, operator, ir.Instr{InstrOpcode: ir.OpcodeExtensionCall, InstrN: uint32(opcode - ast.ExtensionFunctionCodeFirst)})
		return code, noFixup, false, reason, 0
	}
	if libraryOpcode := libraryOpcodeOf(opcode); libraryOpcode != ir.OpcodeInvalid {
		if hostAbiCommandFixedSize(libraryOpcode) {
			code, reason := s.hostAbiCommand(code, cxAtomicOp, operator, libraryOpcode)
			return code, noFixup, false, reason, 0
		}
		call, reason := s.reflectCall(ir.Instr{InstrOpcode: libraryOpcode}, inputs)
		if reason != ReasonNone {
			return code, noFixup, false, reason, 0
		}
		code, reason = s.libraryCall(code, cxAtomicOp, operator, call)
		return code, noFixup, false, reason, 0
	}

	entry := opcodeEntry{}
	if opcode > 0 && opcode < opcodeTableCount {
		entry = s.stateTable[opcode]
	}
	if entry.opcodeEntryOpcode == ir.OpcodeInvalid {
		return code, noFixup, false, ReasonOpcodeOutsideSubset, uint32(opcode)
	}
	if len(inputs) != entry.opcodeEntryInputs || len(outputs) != entry.opcodeEntryOutputs {
		return code, noFixup, false, ReasonOperandCount, 0
	}
	in := ir.Instr{InstrOpcode: entry.opcodeEntryOpcode}
	for i, signatureIndex := range inputs {
		var lowered operand
		var reason ReasonCode
		code, lowered, reason = s.read(code, signatureIndex)
		if reason != ReasonNone {
			return code, noFixup, false, reason, 0
		}
		operandSet(s.stateProgram, &in, i, lowered)
	}
	var store pendingStore
	if len(outputs) == 1 {
		var lowered operand
		var reason ReasonCode
		code, lowered, store, reason = s.writeBegin(code, outputs[0], 0)
		if reason != ReasonNone {
			return code, noFixup, false, reason, 0
		}
		operandSet(s.stateProgram, &in, 2, lowered)
	}
	code = append(code, in)
	return writeEnd(code, store), noFixup, false, ReasonNone, 0
}

// identity lowers opIdentity. It either copies the input by value or writes
// its address as a pointer, by the same type tests opIdentity makes.
func (s *state) identity(code []ir.Instr, inputs []ast.CXTypeSignatureIndex, outputs []ast.CXTypeSignatureIndex) ([]ir.Instr, ReasonCode) {
	if len(inputs) != 1 || len(outputs) != 1 {
		return code, ReasonOperandCount
	}
	prgrm := s.stateProgram
	input := prgrm.CXTypeSignatureFromArrayGet(inputs[0])
	output := prgrm.CXTypeSignatureFromArrayGet(outputs[0])
	var address bool
	switch output.Type {
	case ast.TypeCXArgumentDeprecate:
		element := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(output.Meta)).AssignmentElementGet(prgrm)
		address = ast.CXArgumentTakesAddress(prgrm, element, input)
		if ast.CXArgumentStringSlicePointer(element) {
			address = ast.CXTypeSignaturePassBy(prgrm, input) == opcodetable.PassByReference
		}
	case ast.TypeAtomic, ast.TypeSliceAtomic:
		address = output.PassBy == opcodetable.PassByReference
	case ast.TypePointerAtomic:
		address = !ast.CXTypeSignaturePointerValue(prgrm, input)
	case ast.TypeArrayAtomic:
	case ast.TypePointerArrayAtomic, ast.TypePointerSliceAtomic:
		address = input.PassBy == opcodetable.PassByReference
	case ast.TypeStruct, ast.TypePointerStruct:
		address = ast.CXTypeSignatureStructTakesAddress(prgrm, output, input)
	default:
		return code, ReasonOperandNotScalar
	}

	var source place
	var reason ReasonCode
	if code, source, reason = s.placeOf(code, inputs[0]); reason != ReasonNone {
		return code, reason
	}
	if address {
		code, in, reason := s.addressOf(code, source, true)
		if reason != ReasonNone {
			return code, reason
		}
		code, destination, store, reason := s.writeBegin(code, outputs[0], machinePointerSizeBytes)
		if reason != ReasonNone {
			return code, reason
		}
		operandSet(s.stateProgram, &in, 2, destination)
		return writeEnd(append(code, in), store), ReasonNone
	}
	code, sourceOperand, reason := s.placeRead(code, source)
	if reason != ReasonNone {
		return code, reason
	}
	code, destination, store, reason := s.writeBegin(code, outputs[0], sourceOperand.operandSizeBytes)
	if reason != ReasonNone {
		return code, reason
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeMove, InstrN: sourceOperand.operandSizeBytes}
	operandSet(s.stateProgram, &in, 0, sourceOperand)
	operandSet(s.stateProgram, &in, 2, destination)
	return writeEnd(append(code, in), store), ReasonNone
}

// addressOf returns an instruction that writes the address of p as a
// pointer, its output operand still to set. A pointer value of the program
// to a heap object points to its header, as PointerOfAddress makes it.
func (s *state) addressOf(code []ir.Instr, p place, pointer bool) ([]ir.Instr, ir.Instr, ReasonCode) {
	if p.placeComputed {
		in := ir.Instr{InstrOpcode: ir.OpcodeAddressPointer, InstrA: p.placeOffset, InstrM: p.placeConstant}
		if pointer {
			in.InstrN = 1
		}
		return code, in, ReasonNone
	}
	lowered, reason := s.placeStatic(p)
	if reason != ReasonNone {
		return code, ir.Instr{}, reason
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeAddressOf}
	operandSet(s.stateProgram, &in, 0, lowered)
	return code, in, ReasonNone
}

// test lowers opTest. assert compares two strs by their bytes, chosen by the
// type of the first input, and any other values by their memory.
func (s *state) test(code []ir.Instr, inputs []ast.CXTypeSignatureIndex) ([]ir.Instr, ReasonCode) {
	if len(inputs) != 3 {
		return code, ReasonOperandCount
	}
	prgrm := s.stateProgram
	first := prgrm.CXTypeSignatureFromArrayGet(inputs[0])
	in := ir.Instr{InstrOpcode: ir.OpcodeTestEqual}
	switch first.Type {
	case ast.TypeCXArgumentDeprecate:
		if prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(first.Meta)).StringTyped() {
			in.InstrOpcode = ir.OpcodeTestStrEqual
		}
	case ast.TypeStruct, ast.TypePointerStruct:
		fields := prgrm.CXTypeSignatureStructFromArrayGet(first.Meta).Fields
		if len(fields) > 0 && prgrm.CXArgFromArrayGet(fields[len(fields)-1]).StringTyped() {
			in.InstrOpcode = ir.OpcodeTestStrEqual
		}
	case ast.TypeAtomic, ast.TypePointerAtomic, ast.TypeArrayAtomic, ast.TypePointerArrayAtomic, ast.TypeSliceAtomic:
	default:
		return code, ReasonOperandNotScalar
	}
	for i, signatureIndex := range inputs {
		var lowered operand
		var reason ReasonCode
		code, lowered, reason = s.read(code, signatureIndex)
		if reason != ReasonNone {
			return code, reason
		}
		operandSet(s.stateProgram, &in, i, lowered)
		switch i {
		case 0:
			in.InstrN = lowered.operandSizeBytes
		case 1:
			in.InstrM = lowered.operandSizeBytes
		}
	}
	return append(code, in), ReasonNone
}

// call lowers a call of a function, as stepCallRun and
// stepReturnRun do: wipe the callee frame, copy the inputs or their addresses,
// call, then copy the outputs the caller receives. The addresses of the
// outputs are computed after the call, as stepReturnRun computes them.
func (s *state) call(code []ir.Instr, cxAtomicOp *ast.CXAtomicOperator, callee *ast.CXFunction) ([]ir.Instr, ReasonCode) {
	prgrm := s.stateProgram
	inputs := cxAtomicOp.InputsGet(prgrm)
	outputs := cxAtomicOp.OutputsGet(prgrm)
	calleeInputs := callee.InputsGet(prgrm)
	calleeOutputs := callee.OutputsGet(prgrm)
	if len(inputs) > len(calleeInputs) {
		return code, ReasonOperandCount
	}

	calleeFrameSizeBytes := pointerToUint32(s.stateProgram, callee.FrameSizeBytes)
	code = append(code, ir.Instr{InstrOpcode: ir.OpcodeCallFrame, InstrN: calleeFrameSizeBytes})
	for i, signatureIndex := range inputs {
		destination, reason := s.slot(calleeInputs[i], calleeFrameSizeBytes)
		if reason != ReasonNone {
			return code, ReasonCalleeLayout
		}
		if code, reason = s.callArgument(code, signatureIndex, destination); reason != ReasonNone {
			return code, reason
		}
	}

	code = append(code, ir.Instr{InstrOpcode: ir.OpcodeCall, InstrM: ast.CXFunctionGidSlot(cxAtomicOp.Callee)})
	var sources []ir.Slot
	for i, signatureIndex := range calleeOutputs {
		if i >= len(outputs) {
			continue
		}
		source, reason := s.slot(signatureIndex, calleeFrameSizeBytes)
		if reason != ReasonNone {
			return code, ReasonCalleeLayout
		}
		sources = append(sources, source)
	}
	return s.callResults(code, outputs, sources)
}

// callArgument copies the input signatureIndex of a call, or its address
// when it is passed by reference, to destination in the frame at sp.
func (s *state) callArgument(code []ir.Instr, signatureIndex ast.CXTypeSignatureIndex, destination ir.Slot) ([]ir.Instr, ReasonCode) {
	prgrm := s.stateProgram
	signature := prgrm.CXTypeSignatureFromArrayGet(signatureIndex)
	byReference := signature.PassBy == opcodetable.PassByReference
	if signature.Type == ast.TypeCXArgumentDeprecate {
		byReference = byReference || prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(signature.Meta)).PassBy == opcodetable.PassByReference
	}
	var source place
	var reason ReasonCode
	if code, source, reason = s.placeOf(code, signatureIndex); reason != ReasonNone {
		return code, reason
	}
	var sourceOperand operand
	if byReference {
		if signature.InnerReference(prgrm) {
			return code, ReasonOperandByReference
		}
		var in ir.Instr
		if code, in, reason = s.addressOf(code, source, true); reason != ReasonNone {
			return code, reason
		}
		sourceOperand = operand{operandOffset: s.scratch(machinePointerSizeBytes), operandSizeBytes: machinePointerSizeBytes}
		operandSet(s.stateProgram, &in, 2, sourceOperand)
		code = append(code, in)
	} else if code, sourceOperand, reason = s.placeRead(code, source); reason != ReasonNone {
		return code, reason
	}
	in := ir.Instr{InstrOpcode: ir.OpcodeCallArg, InstrC: destination.SlotOffset, InstrN: sourceOperand.operandSizeBytes}
	operandSet(s.stateProgram, &in, 0, sourceOperand)
	return append(code, in), ReasonNone
}

// callResults copies the outputs of the call that just returned, from the
// sources in its frame at sp, to the operands outputs. A computed output
// goes through scratch.
func (s *state) callResults(code []ir.Instr, outputs []ast.CXTypeSignatureIndex, sources []ir.Slot) ([]ir.Instr, ReasonCode) {
	for i, source := range sources {
		var reason ReasonCode
		var tail []ir.Instr
		var destination place
		if tail, destination, reason = s.placeOf(nil, outputs[i]); reason != ReasonNone {
			return code, reason
		}
		in := ir.Instr{InstrOpcode: ir.OpcodeCallResult, InstrA: source.SlotOffset, InstrN: source.SlotSizeBytes}
		if !destination.placeComputed {
			lowered, reason := s.placeStatic(destination)
			if reason != ReasonNone {
				return code, reason
			}
			operandSet(s.stateProgram, &in, 2, lowered)
			code = append(code, in)
			continue
		}
		scratchOperand := operand{operandOffset: s.scratch(source.SlotSizeBytes), operandSizeBytes: source.SlotSizeBytes}
		operandSet(s.stateProgram, &in, 2, scratchOperand)
		code = append(code, in)
		code = append(code, tail...)
		code = append(code, ir.Instr{
			InstrOpcode: ir.OpcodeAddressStore,
			InstrD:      1,
			InstrA:      scratchOperand.operandOffset,
			InstrC:      destination.placeOffset,
			InstrM:      destination.placeConstant,
			InstrN:      source.SlotSizeBytes,
		})
	}
	return code, ReasonNone
}

// slots lowers the inputs or outputs of a function to frame slots.
func (s *state) slots(signatures []ast.CXTypeSignatureIndex, frameSizeBytes uint32) ([]ir.Slot, ReasonCode) {
	slots := make([]ir.Slot, len(signatures))
	for i, signatureIndex := range signatures {
		slot, reason := s.slot(signatureIndex, frameSizeBytes)
		if reason != ReasonNone {
			return nil, reason
		}
		slots[i] = slot
	}
	return slots, ReasonNone
}

// slot lowers a function input or output, which must be a plain variable
// inside a frame of frameSizeBytes bytes.
func (s *state) slot(signatureIndex ast.CXTypeSignatureIndex, frameSizeBytes uint32) (ir.Slot, ReasonCode) {
	code, p, reason := s.placeOf(nil, signatureIndex)
	if reason != ReasonNone {
		return ir.Slot{}, reason
	}
	if len(code) > 0 || p.placeComputed || !p.placeFrame || uint64(p.placeOffset)+uint64(p.placeSizeBytes) > uint64(frameSizeBytes) {
		return ir.Slot{}, ReasonOperandOutsideData
	}
	return ir.Slot{SlotOffset: p.placeOffset, SlotSizeBytes: p.placeSizeBytes}, ReasonNone
}

// read lowers an input operand. A computed place is loaded into scratch.
func (s *state) read(code []ir.Instr, signatureIndex ast.CXTypeSignatureIndex) ([]ir.Instr, operand, ReasonCode) {
	code, p, reason := s.placeOf(code, signatureIndex)
	if reason != ReasonNone {
		return code, operand{}, reason
	}
	return s.placeRead(code, p)
}

// placeRead returns p as an operand, loading a computed place into scratch.
func (s *state) placeRead(code []ir.Instr, p place) ([]ir.Instr, operand, ReasonCode) {
	if !p.placeComputed {
		lowered, reason := s.placeStatic(p)
		return code, lowered, reason
	}
	lowered := operand{operandOffset: s.scratch(p.placeSizeBytes), operandSizeBytes: p.placeSizeBytes}
	return append(code, ir.Instr{
		InstrOpcode: ir.OpcodeAddressLoad,
		InstrA:      p.placeOffset,
		InstrM:      p.placeConstant,
		InstrN:      p.placeSizeBytes,
		InstrC:      lowered.operandOffset,
	}), lowered, ReasonNone
}

// writeBegin lowers an output operand that an instruction writes sizeBytes bytes
// to, or as many bytes as the operand has when sizeBytes is 0. A computed place
// is written to scratch and copied to its address by writeEnd.
func (s *state) writeBegin(code []ir.Instr, signatureIndex ast.CXTypeSignatureIndex, sizeBytes uint32) ([]ir.Instr, operand, pendingStore, ReasonCode) {
	code, p, reason := s.placeOf(code, signatureIndex)
	if reason != ReasonNone {
		return code, operand{}, pendingStore{}, reason
	}
	if sizeBytes != 0 {
		p.placeSizeBytes = sizeBytes
	}
	if !p.placeComputed {
		lowered, reason := s.placeStatic(p)
		return code, lowered, pendingStore{}, reason
	}
	lowered := operand{operandOffset: s.scratch(p.placeSizeBytes), operandSizeBytes: p.placeSizeBytes}
	return code, lowered, pendingStore{
		pendingStoreActive: true,
		pendingStoreInstr: ir.Instr{
			InstrOpcode: ir.OpcodeAddressStore,
			InstrD:      1,
			InstrA:      lowered.operandOffset,
			InstrC:      p.placeOffset,
			InstrM:      p.placeConstant,
			InstrN:      p.placeSizeBytes,
		},
	}, ReasonNone
}

// scratch reserves sizeBytes bytes of scratch for the current expression and
// returns their absolute address.
func (s *state) scratch(sizeBytes uint32) uint32 {
	address := s.stateDataEnd + s.stateHeapSizeBytes + uint32(len(s.stateImage.ImageTypeTable)) + s.stateScratchUsed
	s.stateScratchUsed += sizeBytes
	if s.stateScratchUsed > s.stateImage.ImageScratchSizeBytes {
		s.stateImage.ImageScratchSizeBytes = s.stateScratchUsed
	}
	return address
}

// placeStatic checks a static place and returns it as an operand. A stack
// offset is relative to the frame and must be inside the frame of the
// current function. The old loop lets a larger one run into the data
// segment. An absolute place must be inside the data segment.
func (s *state) placeStatic(p place) (operand, ReasonCode) {
	lowered := operand{operandOffset: p.placeOffset, operandFrame: p.placeFrame, operandSizeBytes: p.placeSizeBytes}
	if p.placeFrame && uint64(p.placeOffset)+uint64(p.placeSizeBytes) > uint64(s.stateFrameSizeBytes) {
		return operand{}, ReasonOperandOutsideFrame
	}
	if !p.placeFrame && (p.placeOffset < s.stateDataStart || uint64(p.placeOffset)+uint64(p.placeSizeBytes) > uint64(s.stateDataEnd)) {
		return operand{}, ReasonOperandOutsideData
	}
	return lowered, ReasonNone
}

// placeOf lowers the address computation of an operand, the steps
// FinalOffsetGet takes for its type signature. Each index, dereference and
// field becomes code. A place without index or dereference stays static,
// with its field offsets added.
func (s *state) placeOf(code []ir.Instr, signatureIndex ast.CXTypeSignatureIndex) ([]ir.Instr, place, ReasonCode) {
	code, p, reason := s.placeOfSignature(code, signatureIndex)
	if reason == ReasonNone {
		s.readOnlyAdd(signatureIndex, p)
	}
	return code, p, reason
}

// placeOfSignature is placeOf without recording literals.
func (s *state) placeOfSignature(code []ir.Instr, signatureIndex ast.CXTypeSignatureIndex) ([]ir.Instr, place, ReasonCode) {
	prgrm := s.stateProgram
	signature := prgrm.CXTypeSignatureFromArrayGet(signatureIndex)
	sizeBytes := pointerToUint32(s.stateProgram, signature.SizeGet(prgrm, false))
	var p place
	var reason ReasonCode
	switch signature.Type {
	case ast.TypeAtomic:
		return s.placeBase(code, signature.Offset, sizeBytes)
	case ast.TypePointerAtomic:
		if signature.Deref {
			return code, place{}, ReasonOperandIndexed
		}
		return s.placeBase(code, signature.Offset, sizeBytes)
	case ast.TypeArrayAtomic, ast.TypePointerArrayAtomic:
		if code, p, reason = s.placeBase(code, signature.Offset, sizeBytes); reason != ReasonNone {
			return code, p, reason
		}
		if signature.Type == ast.TypePointerArrayAtomic {
			if !signature.Deref {
				return code, p, ReasonNone
			}
			if code, reason = s.placeDeref(code, &p); reason != ReasonNone {
				return code, p, reason
			}
		}
		details := prgrm.CXTypeSignatureArrayFromArrayGet(signature.Meta)
		elementSizeBytes := pointerToUint32(s.stateProgram, valuetypes.Code(details.Meta).Size())
		for i, indexSignature := range details.Indexes {
			if i >= len(details.Lengths) {
				return code, p, ReasonOperandIndexed
			}
			stride := pointerToUint32(s.stateProgram, valuetypes.TotalLength(details.Lengths[i+1:])) * elementSizeBytes
			if code, reason = s.placeIndex(code, &p, indexSignature, stride, pointerToUint32(s.stateProgram, details.Lengths[i])); reason != ReasonNone {
				return code, p, reason
			}
		}
		return code, p, ReasonNone
	case ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		if code, p, reason = s.placeBase(code, signature.Offset, sizeBytes); reason != ReasonNone {
			return code, p, reason
		}
		details := prgrm.CXTypeSignatureArrayFromArrayGet(signature.Meta)
		if signature.Type == ast.TypePointerSliceAtomic {
			if !signature.Deref {
				return code, p, ReasonNone
			}
			// (*p)[i] indexes the slice p points to.
			if code, reason = s.placeDeref(code, &p); reason != ReasonNone || len(details.Indexes) == 0 {
				return code, p, reason
			}
		}
		// The elements of an outer slice are pointers to the inner slices,
		// as finalOffsetSliceIndexes reads them.
		elementSizeBytes := pointerToUint32(s.stateProgram, valuetypes.Code(details.Meta).Size())
		for i, indexSignature := range details.Indexes {
			stride := elementSizeBytes
			if i+1 < len(details.Lengths) {
				stride = machinePointerSizeBytes
			}
			if code, reason = s.placeSliceIndex(code, &p, indexSignature, stride); reason != ReasonNone {
				return code, p, reason
			}
		}
		return code, p, ReasonNone
	case ast.TypeStruct, ast.TypePointerStruct:
		if code, p, reason = s.placeBase(code, signature.Offset, sizeBytes); reason != ReasonNone {
			return code, p, reason
		}
		if signature.Type == ast.TypePointerStruct && signature.Deref {
			if code, reason = s.placeDeref(code, &p); reason != ReasonNone {
				return code, p, reason
			}
		}
		for _, fieldIndex := range prgrm.CXTypeSignatureStructFromArrayGet(signature.Meta).Fields {
			field := prgrm.CXArgFromArrayGet(fieldIndex)
			placeAdd(&p, pointerToUint32(s.stateProgram, field.Offset))
			if code, reason = s.placeDereferences(code, &p, field); reason != ReasonNone {
				return code, p, reason
			}
		}
		return code, p, ReasonNone
	case ast.TypeCXArgumentDeprecate:
		arg := prgrm.CXArgGet(ast.CXArgumentIndex(signature.Meta))
		if code, p, reason = s.placeBase(code, arg.Offset, sizeBytes); reason != ReasonNone {
			return code, p, reason
		}
		if code, reason = s.placeDereferences(code, &p, arg); reason != ReasonNone {
			return code, p, reason
		}
		for _, fieldIndex := range arg.Fields {
			field := prgrm.CXArgFromArrayGet(fieldIndex)
			placeAdd(&p, pointerToUint32(s.stateProgram, field.Offset))
			if code, reason = s.placeDereferences(code, &p, field); reason != ReasonNone {
				return code, p, reason
			}
		}
		return code, p, ReasonNone
	}
	return code, place{}, ReasonOperandNotScalar
}

// placeBase is a static place at offset, relative to the frame when offset
// is inside the stack. An escaped local lives in a heap object whose pointer
// is in its frame slot, so its place is computed, as frameAddress reads it.
func (s *state) placeBase(code []ir.Instr, offset valuetypes.Pointer, sizeBytes uint32) ([]ir.Instr, place, ReasonCode) {
	if ast.OffsetEscaped(offset) {
		s.stateHeapUsed = true
		p := place{placeOffset: pointerToUint32(s.stateProgram, ast.OffsetEscapedSlot(offset)), placeFrame: true, placeSizeBytes: sizeBytes}
		code, reason := s.placeDeref(code, &p)
		return code, p, reason
	}
	base := pointerToUint32(s.stateProgram, offset)
	return code, place{placeOffset: base, placeFrame: base < s.stateStackSizeBytes, placeSizeBytes: sizeBytes}, ReasonNone
}

// placeSliceIndex replaces p, the place of a slice variable, by the place of
// its element at the i32 at indexSignature, of stride bytes, as
// DereferenceSliceCalculate and finalOffsetSliceIndexes compute it. The
// index is checked against the length of the slice, which the language
// requires (docs/RuntimeChecks.md).
func (s *state) placeSliceIndex(code []ir.Instr, p *place, indexSignature ast.CXTypeSignatureIndex, stride uint32) ([]ir.Instr, ReasonCode) {
	if stride == 0 {
		return code, ReasonOperandIndexed
	}
	s.stateHeapUsed = true
	code, indexPlace, reason := s.placeOf(code, indexSignature)
	if reason != ReasonNone {
		return code, reason
	}
	indexPlace.placeSizeBytes = 4
	code, index, reason := s.placeRead(code, indexPlace)
	if reason != ReasonNone {
		return code, reason
	}
	in := ir.Instr{InstrN: stride}
	operandSet(s.stateProgram, &in, 1, index)
	if p.placeComputed {
		in.InstrOpcode = ir.OpcodeAddressSliceIndex
		in.InstrA = p.placeOffset
		in.InstrM = p.placeConstant
		in.InstrC = p.placeOffset
	} else {
		slot, reason := s.placeStatic(place{placeOffset: p.placeOffset, placeFrame: p.placeFrame, placeSizeBytes: machinePointerSizeBytes})
		if reason != ReasonNone {
			return code, reason
		}
		in.InstrOpcode = ir.OpcodeAddressSliceIndexStatic
		operandSet(s.stateProgram, &in, 0, slot)
		in.InstrC = s.scratch(4)
	}
	*p = place{placeOffset: in.InstrC, placeComputed: true, placeSizeBytes: p.placeSizeBytes}
	return append(code, in), ReasonNone
}

// placeDereferences follows the DereferenceOperations of arg as
// calculateDereferencesCompute in t3 does. Array and slice steps are skipped
// when arg has no indexes.
func (s *state) placeDereferences(code []ir.Instr, p *place, arg *ast.CXArgument) ([]ir.Instr, ReasonCode) {
	indexCount := 0
	derefPointer := false
	pointerFollowed, sliceIndexed := false, false
	var reason ReasonCode
	operations := arg.DereferenceOperations
	for i := 0; i < len(operations); i++ {
		operation := operations[i]
		if len(arg.Indexes) == 0 && operation != opcodetable.DerefPointer {
			continue
		}
		if s.sliceFieldIndexed(arg, operations[i:], indexCount) {
			// The slice of a field: DereferenceArrayCalculate indexes it unchecked, then
			// calculateDereferencesCompute moves into the slice object and checks it.
			stride := pointerToUint32(s.stateProgram, ast.DerefSizeGet(s.stateProgram, arg, indexCount, true, true))
			if code, reason = s.placeSliceIndex(code, p, arg.Indexes[indexCount], stride); reason != ReasonNone {
				return code, reason
			}
			sliceIndexed = true
			indexCount++
			i++
			continue
		}
		switch operation {
		case opcodetable.DerefSlice:
			if indexCount >= len(arg.Indexes) {
				return code, ReasonOperandIndexed
			}
			stride := pointerToUint32(s.stateProgram, ast.DerefSizeGet(s.stateProgram, arg, indexCount, derefPointer, false))
			derefPointer = false
			if code, reason = s.placeSliceIndex(code, p, arg.Indexes[indexCount], stride); reason != ReasonNone {
				return code, reason
			}
			sliceIndexed = true
			indexCount++
		case opcodetable.DerefArray:
			if indexCount >= len(arg.Indexes) || indexCount >= len(arg.Lengths) {
				return code, ReasonOperandIndexed
			}
			// The stride of DereferenceArrayCalculate: the lengths after this
			// one up to a slice dimension, whose elements are slice pointers.
			elementSizeBytes := ast.DerefSizeGet(s.stateProgram, arg, indexCount, derefPointer, true)
			lengths := arg.Lengths[indexCount+1:]
			if direct, behind := arg.DirectDimensions(); behind && indexCount < direct {
				lengths = arg.Lengths[indexCount+1 : direct]
			}
			elements := valuetypes.Pointer(1)
			for _, elementCount := range lengths {
				if elementCount == 0 {
					elementSizeBytes = valuetypes.PointerSizeBytes
					break
				}
				elements *= elementCount
			}
			stride := pointerToUint32(s.stateProgram, elements*elementSizeBytes)
			derefPointer = false
			if code, reason = s.placeIndex(code, p, arg.Indexes[indexCount], stride, pointerToUint32(s.stateProgram, arg.Lengths[indexCount])); reason != ReasonNone {
				return code, reason
			}
			indexCount++
		case opcodetable.DerefPointer:
			if code, reason = s.placeDeref(code, p); reason != ReasonNone {
				return code, reason
			}
			derefPointer, pointerFollowed = true, true
		}
	}
	if pointerFollowed && !sliceIndexed && arg.SliceTyped() && len(arg.Fields) == 0 {
		// calculateDereferencesCompute moves such a place into the slice
		// object when the pointer is on the heap, which is not lowered.
		return code, ReasonOperandHeap
	}
	return code, ReasonNone
}

// placeIndex adds the i32 at indexSignature times stride to p, which
// becomes computed, and checks it against elementCount. The old loop reads 4
// bytes at the index whatever its type.
func (s *state) placeIndex(code []ir.Instr, p *place, indexSignature ast.CXTypeSignatureIndex, stride uint32, elementCount uint32) ([]ir.Instr, ReasonCode) {
	if elementCount == 0 {
		// A dimension of length 0 is a slice field, on the heap.
		return code, ReasonOperandHeap
	}
	code, indexPlace, reason := s.placeOf(code, indexSignature)
	if reason != ReasonNone {
		return code, reason
	}
	indexPlace.placeSizeBytes = 4
	code, index, reason := s.placeRead(code, indexPlace)
	if reason != ReasonNone {
		return code, reason
	}
	in := ir.Instr{InstrN: stride, InstrAux: elementCount}
	operandSet(s.stateProgram, &in, 1, index)
	if p.placeComputed {
		in.InstrOpcode = ir.OpcodeAddressIndex
		in.InstrA = p.placeOffset
		in.InstrM = p.placeConstant
		in.InstrC = p.placeOffset
	} else {
		base, reason := s.placeStatic(place{placeOffset: p.placeOffset, placeFrame: p.placeFrame})
		if reason != ReasonNone {
			return code, reason
		}
		in.InstrOpcode = ir.OpcodeAddressIndexStatic
		operandSet(s.stateProgram, &in, 0, base)
		in.InstrC = s.scratch(4)
	}
	*p = place{placeOffset: in.InstrC, placeComputed: true, placeSizeBytes: p.placeSizeBytes}
	return append(code, in), ReasonNone
}

// placeDeref replaces p by the pointer stored at p.
func (s *state) placeDeref(code []ir.Instr, p *place) ([]ir.Instr, ReasonCode) {
	var in ir.Instr
	if p.placeComputed {
		in = ir.Instr{InstrOpcode: ir.OpcodeAddressDeref, InstrA: p.placeOffset, InstrM: p.placeConstant, InstrC: p.placeOffset}
	} else {
		pointer, reason := s.placeStatic(place{placeOffset: p.placeOffset, placeFrame: p.placeFrame, placeSizeBytes: machinePointerSizeBytes})
		if reason != ReasonNone {
			return code, reason
		}
		in = ir.Instr{InstrOpcode: ir.OpcodeAddressDerefStatic, InstrC: s.scratch(4)}
		operandSet(s.stateProgram, &in, 0, pointer)
	}
	*p = place{placeOffset: in.InstrC, placeComputed: true, placeSizeBytes: p.placeSizeBytes}
	return append(code, in), ReasonNone
}

// file returns the index of the path of file in ImageFileNames, adding it
// when new.
func (s *state) file(file ast.SourceFileGid) uint32 {
	if index, found := s.stateFiles[file]; found {
		return index
	}
	index := uint32(len(s.stateImage.ImageFileNames))
	s.stateImage.ImageFileNames = append(s.stateImage.ImageFileNames, ir.ImageNameText(s.stateProgram.CXProgramSourceFileText(file)))
	s.stateFiles[file] = index
	return index
}

// libraryBuffer lowers a byte buffer input as the address and the byte size
// of the ui8 array, each a pointer, at offset of the block. The vm form
// reads or fills memory there, as the old loop does at the array's offset.
// anyType takes a value of any type, the struct value of the reflect library
// and the value of the serialize library, and the structs of the cxir library.
func (s *state) libraryBuffer(code []ir.Instr, signatureIndex ast.CXTypeSignatureIndex, offset uint32, anyType bool) ([]ir.Instr, ReasonCode) {
	prgrm := s.stateProgram
	signature := prgrm.CXTypeSignatureFromArrayGet(signatureIndex)
	if !anyType && (signature.Type != ast.TypeArrayAtomic || signature.TypeGet(prgrm) != valuetypes.UI8) {
		return code, ReasonOperandNotScalar
	}
	code, p, reason := s.placeOf(code, signatureIndex)
	if reason != ReasonNone {
		return code, reason
	}
	code, address, reason := s.addressOf(code, p, false)
	if reason != ReasonNone {
		return code, reason
	}
	addressSlot := operand{operandOffset: s.scratch(machinePointerSizeBytes), operandSizeBytes: machinePointerSizeBytes}
	operandSet(s.stateProgram, &address, 2, addressSlot)
	// OpcodeAddressOf of an absolute A writes A itself, here the size.
	sizeSlot := operand{operandOffset: s.scratch(machinePointerSizeBytes), operandSizeBytes: machinePointerSizeBytes}
	sizeInstr := ir.Instr{InstrOpcode: ir.OpcodeAddressOf, InstrA: p.placeSizeBytes}
	operandSet(s.stateProgram, &sizeInstr, 2, sizeSlot)
	addressArg := ir.Instr{InstrOpcode: ir.OpcodeCallArg, InstrC: offset, InstrN: machinePointerSizeBytes}
	operandSet(s.stateProgram, &addressArg, 0, addressSlot)
	sizeArg := ir.Instr{InstrOpcode: ir.OpcodeCallArg, InstrC: offset + machinePointerSizeBytes, InstrN: machinePointerSizeBytes}
	operandSet(s.stateProgram, &sizeArg, 0, sizeSlot)
	return append(code, address, sizeInstr, addressArg, sizeArg), ReasonNone
}

// libraryCall lowers a call of a system library function that runs on vm,
// as call lowers a call: a block at sp holds the inputs and then the
// outputs at the offsets of the native function, call runs the function on
// it, and the outputs are copied out.
func (s *state) libraryCall(code []ir.Instr, cxAtomicOp *ast.CXAtomicOperator, callee *ast.CXFunction, call ir.Instr) ([]ir.Instr, ReasonCode) {
	prgrm := s.stateProgram
	inputs := cxAtomicOp.InputsGet(prgrm)
	outputs := cxAtomicOp.OutputsGet(prgrm)
	calleeInputs := callee.InputsGet(prgrm)
	calleeOutputs := callee.OutputsGet(prgrm)
	if len(inputs) != len(calleeInputs) || len(outputs) > len(calleeOutputs) {
		return code, ReasonOperandCount
	}
	const blockLimit = ^uint32(0)
	// A byte buffer input has no size of its own, so it takes the two
	// pointers libraryBuffer writes.
	inputSlots := make([]ir.Slot, len(calleeInputs))
	for i, signatureIndex := range calleeInputs {
		if libraryBufferInput(prgrm, signatureIndex) {
			inputSlots[i].SlotSizeBytes = 2 * machinePointerSizeBytes
			continue
		}
		slot, reason := s.slot(signatureIndex, blockLimit)
		if reason != ReasonNone {
			return code, ReasonCalleeLayout
		}
		inputSlots[i] = slot
	}
	outputSlots, reason := s.slots(calleeOutputs, blockLimit)
	if reason != ReasonNone {
		return code, ReasonCalleeLayout
	}
	// The signatures give the sizes. The block packs the inputs and then the
	// outputs in order, the layout the vm form of the function reads.
	blockSizeBytes := uint32(0)
	for _, slots := range [][]ir.Slot{inputSlots, outputSlots} {
		for i := range slots {
			slots[i].SlotOffset = blockSizeBytes
			blockSizeBytes += slots[i].SlotSizeBytes
		}
	}

	code = append(code, ir.Instr{InstrOpcode: ir.OpcodeCallFrame, InstrN: blockSizeBytes})
	for i, signatureIndex := range inputs {
		if libraryBufferInput(prgrm, calleeInputs[i]) {
			if call.InstrOpcode == ir.OpcodeReflectCxTypeOfValueGet {
				continue
			}
			if code, reason = s.libraryBuffer(code, signatureIndex, inputSlots[i].SlotOffset, ir.OpcodeTypeTableReads(call.InstrOpcode) || ir.OpcodeCxir(call.InstrOpcode)); reason != ReasonNone {
				return code, reason
			}
			continue
		}
		if ast.CXTypeSignaturePassBy(prgrm, prgrm.CXTypeSignatureFromArrayGet(signatureIndex)) == opcodetable.PassByReference {
			return code, ReasonOperandByReference
		}
		var inputOperand operand
		if code, inputOperand, reason = s.read(code, signatureIndex); reason != ReasonNone {
			return code, reason
		}
		if inputOperand.operandSizeBytes != inputSlots[i].SlotSizeBytes {
			return code, ReasonOperandCount
		}
		in := ir.Instr{InstrOpcode: ir.OpcodeCallArg, InstrC: inputSlots[i].SlotOffset, InstrN: inputOperand.operandSizeBytes}
		operandSet(s.stateProgram, &in, 0, inputOperand)
		code = append(code, in)
	}
	if call.InstrOpcode == ir.OpcodeFileReadAllText && len(outputs) > 0 {
		// A failed read leaves the str output as it was, so it goes in first.
		var outputOperand operand
		if code, outputOperand, reason = s.read(code, outputs[0]); reason != ReasonNone {
			return code, reason
		}
		in := ir.Instr{InstrOpcode: ir.OpcodeCallArg, InstrC: outputSlots[0].SlotOffset, InstrN: outputOperand.operandSizeBytes}
		operandSet(s.stateProgram, &in, 0, outputOperand)
		code = append(code, in)
	}
	code = append(code, call)
	if code, reason = s.callResults(code, outputs, outputSlots[:len(outputs)]); reason != ReasonNone || !ir.OpcodeLibraryAllocates(call.InstrOpcode) {
		return code, reason
	}
	s.stateHeapUsed = true
	return append(code, ir.Instr{InstrOpcode: ir.OpcodeHeapCollect}), ReasonNone
}

// opcodePrints reports whether the built-in opcode prints, printf,
// string.PrintLine or a typed print. In ModeInstant and ModeThread an
// OpcodeOutputHandOff follows it (decision D142).
func (s *state) opcodePrints(opcode int) bool {
	if opcode == s.statePrintfCode || opcode == s.statePrintLineCode {
		return true
	}
	if opcode <= 0 || opcode >= opcodeTableCount {
		return false
	}
	switch s.stateTable[opcode].opcodeEntryOpcode {
	case ir.OpcodeBoolPrint, ir.OpcodeI8Print, ir.OpcodeI16Print, ir.OpcodeI32Print, ir.OpcodeI64Print,
		ir.OpcodeUI8Print, ir.OpcodeUI16Print, ir.OpcodeUI32Print, ir.OpcodeUI64Print, ir.OpcodeF32Print, ir.OpcodeF64Print:
		return true
	}
	return false
}
