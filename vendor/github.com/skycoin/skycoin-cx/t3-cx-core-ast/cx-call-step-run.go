package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	//"fmt"
)

func stepReturnRun(prgrm *CXProgram, call *CXCall) error {
	// going back to the previous call
	prgrm.CallStackTop--
	if !prgrm.CallStackTop.Valid() {
		// then the program finished
		prgrm.ProgramHalted = true
		return nil
	}

	// copying the outputs to the previous stack frame
	returnAddr := &prgrm.CallStack[prgrm.CallStackTop]
	returnOp := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(returnAddr.Function)
	returnLine := returnAddr.ExpressionIndex
	returnFP := returnAddr.FramePointer
	fp := call.FramePointer

	expr := returnOp.Expressions[returnLine]

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0097.
	cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		return err
	}

	cxAtomicOpOutputs := cxAtomicOp.OutputsGet(prgrm)
	lenOuts := len(cxAtomicOpOutputs)
	callOperatorOutputs := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(call.Function).OutputsGet(prgrm)
	for i, outputIdx := range callOperatorOutputs {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0098.
		output := prgrm.CXTypeSignatureFromArrayGet(outputIdx)
		// Continuing if there is no receiving variable available.
		if i >= lenOuts {
			continue
		}

		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0099.
		cxAtomicOpOutput := prgrm.CXTypeSignatureFromArrayGet(cxAtomicOpOutputs[i])
		valuetypes.SliceByteWrite(prgrm.Memory, FinalOffsetGet(prgrm, returnFP, nil, cxAtomicOpOutput),
			valuetypes.SliceByteGet(prgrm.Memory, FinalOffsetGet(prgrm, fp, nil, output), output.SizeGet(prgrm, false)))
	}

	// return the stack pointer to its previous state
	prgrm.Stack.Pointer = fp
	// we'll now execute the next command
	prgrm.CallStack[prgrm.CallStackTop].ExpressionIndex++
	// calling the actual command
	// prgrm.CallStack[prgrm.CallStackTop].Call(prgrm)
	return nil
}

func stepDeclarationRun(prgrm *CXProgram, cxAtomicOp *CXAtomicOperator) error {
	newCall := &prgrm.CallStack[prgrm.CallStackTop]
	newFP := newCall.FramePointer
	cxAtomicOpOutputs := cxAtomicOp.OutputsGet(prgrm)
	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
	// Now an arena getter, site S0101.
	cxAtomicOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(cxAtomicOpOutputs[0])
	outputSizeBytes := cxAtomicOutputTypeSig.SizeGet(prgrm, false)
	var offset valuetypes.Pointer
	if cxAtomicOutputTypeSig.Type == TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1630.
		offset = prgrm.CXArgGet(CXArgumentIndex(cxAtomicOutputTypeSig.Meta)).Offset
	} else if cxAtomicOutputTypeSig.Type == TypeAtomic || cxAtomicOutputTypeSig.Type == TypePointerAtomic {
		offset = cxAtomicOutputTypeSig.Offset
	} else if cxAtomicOutputTypeSig.Type == TypeArrayAtomic {
		offset = cxAtomicOutputTypeSig.Offset
	} else if cxAtomicOutputTypeSig.Type == TypePointerArrayAtomic {
		offset = cxAtomicOutputTypeSig.Offset
	} else if cxAtomicOutputTypeSig.Type == TypeSliceAtomic {
		offset = cxAtomicOutputTypeSig.Offset
	} else if cxAtomicOutputTypeSig.Type == TypePointerSliceAtomic {
		offset = cxAtomicOutputTypeSig.Offset
	} else if cxAtomicOutputTypeSig.Type == TypeStruct {
		offset = cxAtomicOutputTypeSig.Offset
	} else if cxAtomicOutputTypeSig.Type == TypePointerStruct {
		offset = cxAtomicOutputTypeSig.Offset
	} else {
		RuntimeFaultRaise(prgrm, RuntimeTypeUnknown{})
		return nil
	}

	if OffsetEscaped(offset) {
		// GCREACH: allocates the object of an escaped local, which adds to
		// the GC pressure, see docs/GarbageCollector.md.
		EscapedAllocate(prgrm, newFP, offset, escapedSize(prgrm, cxAtomicOutputTypeSig))
		return nil
	}
	for c := valuetypes.Pointer(0); c < outputSizeBytes; c++ {
		prgrm.Memory[newFP+offset+c] = 0
	}

	return nil
}

// nativeShownRun runs the native callee with the state of the run around it. The
// opcodes of runstate.CxRunStateOpcodeShown hold every library and registered function.
func nativeShownRun(prgrm *CXProgram, callee *CXFunction, inputValues []CXValue, outputValues []CXValue) {
	previous := prgrm.CxRunState.CxRunStateOpcodeBegin(callee.Opcode)
	if callee.Opcode == opcodetable.OpLibraryCall {
		libraryCall(prgrm, callee, inputValues, outputValues)
	} else if !OpcodeDispatch(prgrm, callee.Opcode, inputValues, outputValues) && !extensionCall(prgrm, callee.Opcode, inputValues, outputValues) {
		RuntimeFaultRaise(prgrm, RuntimeOpcodeUnlinked(callee.Opcode))
	}
	prgrm.CxRunState.CxRunStateCodeSet(previous)
}

func stepNativeRun(prgrm *CXProgram, expr *CXExpression, cxAtomicOp *CXAtomicOperator, callee *CXFunction, inputScratch *[]CXValue, outputScratch *[]CXValue, fp valuetypes.Pointer) error {
	inputs := cxAtomicOp.InputsGet(prgrm)
	inputCount := len(inputs)
	// VIOLATION VMALLOC-002: grows the operand buffers only when RunBuffersPrepare
	// has not sized them, #407.
	if inputCount > len(*inputScratch) {
		*inputScratch = make([]CXValue, inputCount)
	}
	inputValues := (*inputScratch)[:inputCount]

	outputs := cxAtomicOp.OutputsGet(prgrm)
	outputCount := len(outputs)
	if outputCount > len(*outputScratch) {
		*outputScratch = make([]CXValue, outputCount)
	}
	outputValues := (*outputScratch)[:outputCount]

	argIndex := 0
	for inputIndex := 0; inputIndex < inputCount; inputIndex++ {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0104.
		inputTypeSignature := prgrm.CXTypeSignatureFromArrayGet(inputs[inputIndex])
		inputValue := &inputValues[inputIndex]
		inputValue.TypeSignature = inputTypeSignature
		if inputTypeSignature.Type == TypeAtomic {
			// What SizeGet, FinalOffsetGet and TypeGet give an atomic operand (#417).
			code := valuetypes.Code(inputTypeSignature.Meta)
			inputValue.SizeBytes = code.Size()
			inputValue.Offset = frameAddress(prgrm, fp, inputTypeSignature.Offset)
			inputValue.Type = code
		} else if inputTypeSignature.Type == TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0106.
			input := prgrm.CXArgFromArrayGet(CXArgumentIndex(inputTypeSignature.Meta))
			// What SizeGet and FinalOffsetGet give, with one lookup of the argument.
			inputValue.SizeBytes = ArgSizeGet(prgrm, input)
			inputValue.Offset = FinalOffsetGet(prgrm, fp, input, inputTypeSignature)
			inputValue.Type = input.Type
			if input.Type == valuetypes.POINTER {
				inputValue.Type = input.PointerTargetType
			}
		} else {
			inputValue.SizeBytes = inputTypeSignature.SizeGet(prgrm, false)
			inputValue.Offset = FinalOffsetGet(prgrm, fp, nil, inputTypeSignature)
			inputValue.Type = inputTypeSignature.TypeGet(prgrm)
		}

		inputValue.FramePointer = fp
		inputValue.Expression = expr
		argIndex++
	}

	for outputIndex := 0; outputIndex < outputCount; outputIndex++ {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0107.
		outputTypeSignature := prgrm.CXTypeSignatureFromArrayGet(outputs[outputIndex])

		inputValue := &outputValues[outputIndex]
		inputValue.TypeSignature = outputTypeSignature
		if outputTypeSignature.Type == TypeAtomic {
			// What SizeGet, FinalOffsetGet and TypeGet give an atomic operand (#417).
			code := valuetypes.Code(outputTypeSignature.Meta)
			inputValue.SizeBytes = code.Size()
			inputValue.Offset = frameAddress(prgrm, fp, outputTypeSignature.Offset)
			inputValue.Type = code
		} else if outputTypeSignature.Type == TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0109.
			output := prgrm.CXArgFromArrayGet(CXArgumentIndex(outputTypeSignature.Meta))
			inputValue.SizeBytes = ArgSizeGet(prgrm, output)
			inputValue.Offset = FinalOffsetGet(prgrm, fp, output, outputTypeSignature)
			inputValue.Type = output.Type
			if output.Type == valuetypes.POINTER {
				inputValue.Type = output.PointerTargetType
			}
		} else {
			inputValue.SizeBytes = outputTypeSignature.SizeGet(prgrm, false)
			inputValue.Offset = FinalOffsetGet(prgrm, fp, nil, outputTypeSignature)
			inputValue.Type = outputTypeSignature.TypeGet(prgrm)
		}

		inputValue.FramePointer = fp
		inputValue.Expression = expr
		argIndex++
	}

	// A bad index of an operand is a runtime error, and the opcode does not run.
	if prgrm.RuntimeFaultRaised() {
		return nil
	}
	if runstate.CxRunStateOpcodeShown(callee.Opcode) && prgrm.CxRunState.CxRunStateOpcodeWritten(callee.Opcode) {
		nativeShownRun(prgrm, callee, inputValues, outputValues)
	} else if !OpcodeDispatch(prgrm, callee.Opcode, inputValues, outputValues) {
		RuntimeFaultRaise(prgrm, RuntimeOpcodeUnlinked(callee.Opcode))
	}

	// Expr points into fn.Expressions and is valid for this step only.
	for i := range inputValues {
		inputValues[i].Expression = nil
	}
	for i := range outputValues {
		outputValues[i].Expression = nil
	}

	return nil
}

func stepCallRun(prgrm *CXProgram, inputs []CXTypeSignatureIndex, calleeGid CXFunctionGid, callee *CXFunction, fp valuetypes.Pointer) error {
	//TODO: Is this only called for user defined functions?
	/*
	   It was not a native, so we need to create another call
	   with the current expression's operator
	*/
	newFP := prgrm.Stack.Pointer
	if !CallPushCheck(prgrm, callee) {
		return nil
	}

	// The inputs are copied before the push, so an error in one stops the
	// caller, as it does on vm.
	for c := valuetypes.Pointer(0); c < callee.FrameSizeBytes; c++ {
		prgrm.Memory[newFP+c] = 0
	}

	newCallOperatorInputs := callee.InputsGet(prgrm)
	for i, inputIdx := range inputs {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0112.
		input := prgrm.CXTypeSignatureFromArrayGet(inputIdx)
		// An atomic input is passed by its signature only.
		inpPassBy := 0
		if input.Type == TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0114.
			inpPassBy = prgrm.CXArgFromArrayGet(CXArgumentIndex(input.Meta)).PassBy
		}

		var byts []byte

		finalOffset := FinalOffsetGet(prgrm, fp, nil, input)
		if input.PassBy == opcodetable.PassByReference || inpPassBy == opcodetable.PassByReference {
			finalOffset = PointerOfAddress(prgrm, finalOffset)
			var finalOffsetB [valuetypes.PointerSizeBytes]byte
			valuetypes.PtrWrite(finalOffsetB[:], 0, finalOffset)
			byts = finalOffsetB[:]

		} else {
			inputSizeBytes := input.SizeGet(prgrm, false)
			byts = prgrm.Memory[finalOffset : finalOffset+inputSizeBytes]
		}

		if prgrm.RuntimeFaultRaised() {
			return nil
		}
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0115.
		newCallOperatorInputTypeSignature := prgrm.CXTypeSignatureFromArrayGet(newCallOperatorInputs[i])
		// writing inputs to new stack frame
		valuetypes.SliceByteWrite(
			prgrm.Memory,
			FinalOffsetGet(prgrm, newFP, nil, newCallOperatorInputTypeSignature),
			byts)
	}

	if prgrm.RuntimeFaultRaised() {
		return nil
	}
	callPush(prgrm, calleeGid, callee)
	return nil
}

// CallPushCheck is false, with a stack overflow raised, when a call of
// operator does not fit in the call stack or the stack. The caller stays the current call.
func CallPushCheck(prgrm *CXProgram, operator *CXFunction) bool {
	if prgrm.CallStackTop+1 >= opcodetable.CallStackFrameCount || prgrm.Stack.Pointer+operator.FrameSizeBytes > prgrm.ProgramStackSizeOf() {
		RuntimeFaultStackOverflowRaise(prgrm)
		return false
	}
	return true
}

// callPush makes operator, the function gid names, the current call, with its
// frame at the stack pointer, after CallPushCheck.
func callPush(prgrm *CXProgram, gid CXFunctionGid, operator *CXFunction) {
	if !CallPushCheck(prgrm, operator) {
		return
	}
	prgrm.CallStackTop++
	newCall := &prgrm.CallStack[prgrm.CallStackTop]
	newCall.Function = gid
	newCall.ExpressionIndex = 0
	newCall.FramePointer = prgrm.Stack.Pointer
	prgrm.Stack.Pointer += operator.FrameSizeBytes
}

// Call runs the next step of call, whose function fn is, the pointer the run
// loop borrowed from CXFunctionMng for call.Operator.
func (call *CXCall) Call(prgrm *CXProgram, fn *CXFunction, inputScratch *[]CXValue, outputScratch *[]CXValue) error {
	// CX is still single-threaded, so only one stack
	if call.ExpressionIndex >= fn.ExpressionCount {
		/*
		   popping the stack
		*/
		err := stepReturnRun(prgrm, call)
		if err != nil {
			return err
		}

		return nil
	}

	/*
	   continue with call operator's execution
	*/

	// A pointer, not a copy, so nothing escapes to the heap (VMALLOC-001, #407).
	expr := &fn.Expressions[call.ExpressionIndex]
	fp := call.FramePointer

	if expr.Type == CXOperationTypeLine {
		call.ExpressionIndex++
		return nil
	}
	if operationCountEnabled {
		OperationCount++
	}
	if prgrm.ProgramStepLimit != 0 {
		prgrm.ProgramStepCount++
		if prgrm.ProgramStepCount > prgrm.ProgramStepLimit {
			RuntimeFaultRaise(prgrm, RuntimeStepLimit{RuntimeStepLimitSteps: prgrm.ProgramStepLimit})
			return nil
		}
	}

	// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
	// Now an arena getter, site S0116.
	cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		return err
	}
	callee := prgrm.CxIrState.CxIrStateFunctionGetOrNil(cxAtomicOp.Callee)
	// if it's a native, then we just process the arguments with execNative
	//TODO: WHEN WOULD OPERATOR EVER BE NIL?
	if callee == nil {
		// then it's a declaration
		// wiping this declaration's memory (removing garbage)
		err := stepDeclarationRun(prgrm, cxAtomicOp)
		if err != nil {
			return err
		}
		if prgrm.RuntimeFaultRaised() {
			return nil
		}

		call.ExpressionIndex++
	} else if callee.BuiltIn() && callee.Opcode == opcodetable.OpFunctionValueCall {
		return stepFunctionValueCallRun(prgrm, cxAtomicOp, fp)
	} else if callee.BuiltIn() {
		//TODO: SLICES ARE NON ATOMIC
		err := stepNativeRun(prgrm, expr, cxAtomicOp, callee, inputScratch, outputScratch, fp)
		if err != nil {
			return err
		}
		if prgrm.RuntimeFaultRaised() {
			return nil
		}

		call.ExpressionIndex++
	} else {
		//NON-ATOMIC OPERATOR
		err := stepCallRun(prgrm, cxAtomicOp.InputsGet(prgrm), cxAtomicOp.Callee, callee, fp)
		if err != nil {
			return err
		}
	}

	return nil
}

// stepFunctionValueCallRun runs f(x) for a function value f, the first input
// of cxAtomicOp, by calling the function whose CXFunctionGid f holds with
// the other inputs (skycoin-cx#895). The return step writes the results to
// the outputs of cxAtomicOp as for any call.
func stepFunctionValueCallRun(prgrm *CXProgram, cxAtomicOp *CXAtomicOperator, fp valuetypes.Pointer) error {
	inputs := cxAtomicOp.InputsGet(prgrm)
	valueOffset := FinalOffsetGet(prgrm, fp, nil, prgrm.CXTypeSignatureFromArrayGet(inputs[0]))
	if prgrm.RuntimeFaultRaised() {
		return nil
	}
	calleeGid := CXFunctionGid(valuetypes.I64Read(prgrm.Memory, valueOffset))
	callee := FunctionValueTarget(prgrm, calleeGid)
	if callee == nil {
		RuntimeFaultRaise(prgrm, RuntimeFunctionValueNil{})
		return nil
	}
	return stepCallRun(prgrm, inputs[1:], calleeGid, callee, fp)
}

// FunctionValueTarget returns the CX function a function value holding gid
// calls, or nil for 0 or a gid that names no CX function.
func FunctionValueTarget(prgrm *CXProgram, gid CXFunctionGid) *CXFunction {
	functionArena := &prgrm.CxIrState.CXFunctionMng
	index := objmodel.GidIndex(int64(gid))
	// The test of CXFunctionGet, which reports a failure instead.
	if gid == CXFunctionGidNil || objmodel.GidTypeTag(int64(gid)) != CXFunctionGidTypeTag || uint64(index) >= uint64(len(functionArena.CXFunctionMngLive)) ||
		!functionArena.CXFunctionMngLive[index] || functionArena.CXFunctionMngGenerations[index] != objmodel.GidGeneration(int64(gid)) {
		return nil
	}
	target := functionArena.CXFunctionMngSlot(index)
	if target.BuiltIn() {
		return nil
	}
	return target
}
