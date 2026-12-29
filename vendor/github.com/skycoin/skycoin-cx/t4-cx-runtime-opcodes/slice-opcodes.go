package opcodes

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file allocates slices, which
	// adds to the GC pressure, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// TODO: Rework
func OpSliceLen(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var inp0 *ast.CXArgument
	var elementCount valuetypes.Pointer
	if inputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1310.
		inp0 = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[0].TypeSignature.Meta))

		elt := inp0.AssignmentElementGet(prgrm)

		if elt.SliceTyped() {
			sliceOffset := valuetypes.PtrRead(prgrm.Memory, inputs[0].Offset)
			if sliceOffset > 0 && sliceOffset.Valid() {
				elementCount = ast.SliceLenGet(prgrm, sliceOffset)
			}
			// TODO: Had to add elt.Lengths to avoid doing this for arrays, but not entirely sure why
		} else if (elt.PointerTargetType == valuetypes.STR || elt.Type == valuetypes.STR) && elt.Lengths == nil {
			elementCount = valuetypes.StrSizeRead(prgrm.Memory, inputs[0].Offset)
		} else {
			elementCount = elt.Lengths[len(elt.Indexes)]
		}
	} else if inputs[0].TypeSignature.Type == ast.TypeArrayAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1311.
		arrDetails := prgrm.CXTypeSignatureArrayFromArrayGet(inputs[0].TypeSignature.Meta)
		elementCount = arrDetails.Lengths[len(arrDetails.Indexes)]
	} else if inputs[0].TypeSignature.Type == ast.TypeSliceAtomic || inputs[0].TypeSignature.Type == ast.TypePointerSliceAtomic && inputs[0].TypeSignature.Deref {
		sliceOffset := valuetypes.PtrRead(prgrm.Memory, inputs[0].Offset)
		if sliceOffset > 0 && sliceOffset.Valid() {
			elementCount = ast.SliceLenGet(prgrm, sliceOffset)
		}
	} else if inputs[0].TypeSignature.Type == ast.TypeStruct || inputs[0].TypeSignature.Type == ast.TypePointerStruct {
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S1312.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(inputs[0].TypeSignature.Meta)

		fieldCount := len(structDetails.Fields)
		if fieldCount > 0 {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1313.
			fld := prgrm.CXArgFromArrayGet(structDetails.Fields[fieldCount-1])
			fld = fld.AssignmentElementGet(prgrm)

			if fld.SliceTyped() {
				sliceOffset := valuetypes.PtrRead(prgrm.Memory, inputs[0].Offset)
				if sliceOffset > 0 && sliceOffset.Valid() {
					elementCount = ast.SliceLenGet(prgrm, sliceOffset)
				}
				// TODO: Had to add elt.Lengths to avoid doing this for arrays, but not entirely sure why
			} else if (fld.PointerTargetType == valuetypes.STR || fld.Type == valuetypes.STR) && fld.Lengths == nil {
				elementCount = valuetypes.StrSizeRead(prgrm.Memory, inputs[0].Offset)
			} else {
				elementCount = fld.Lengths[len(fld.Indexes)]
			}
		} else {
			ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
			return
		}
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	if uint64(elementCount) > uint64(valuetypes.MaxInt32) {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidCast)
		return
	}
	outputs[0].I32Set(prgrm, int32(elementCount)) // TODO:PTR remove hardcode i32, should use ptr alias.
}

// TODO: Rework
func OpSliceAppend(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var inp0, out0 *ast.CXArgument
	var inp0Type, inp1Type, out0Type valuetypes.Code
	var input0IsSlice, outputIsSlice bool
	if inputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1314.
		inp0 = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[0].TypeSignature.Meta))
		inp0Type = inp0.Type
		if inp0.Type == valuetypes.POINTER {
			inp0Type = inp0.PointerTargetType
		}

		eltInp0 := inp0.AssignmentElementGet(prgrm)
		input0IsSlice = eltInp0.SliceTyped()
	} else if inputs[0].TypeSignature.Type == ast.TypeSliceAtomic || inputs[0].TypeSignature.Type == ast.TypePointerSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1315.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(inputs[0].TypeSignature.Meta)
		inp0Type = valuetypes.Code(sliceDetails.Meta)

		input0IsSlice = true
	} else if inputs[0].TypeSignature.Type == ast.TypeStruct || inputs[0].TypeSignature.Type == ast.TypePointerStruct {
		inp0Type = valuetypes.STRUCT

		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S1316.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(inputs[0].TypeSignature.Meta)
		fieldCount := len(structDetails.Fields)
		if fieldCount > 0 {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1317.
			fld := prgrm.CXArgFromArrayGet(structDetails.Fields[fieldCount-1])
			fld = fld.AssignmentElementGet(prgrm)
			input0IsSlice = fld.SliceTyped()

			inp0Type = fld.Type
			if fld.Type == valuetypes.POINTER {
				inp0Type = fld.PointerTargetType
			}
		}
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	if inputs[1].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1318.
		inp1 := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[1].TypeSignature.Meta))
		inp1Type = inp1.Type
		if inp1.Type == valuetypes.POINTER {
			inp1Type = inp1.PointerTargetType
		}
	} else {
		inp1Type = inputs[1].TypeSignature.TypeGet(prgrm)
	}

	if outputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1319.
		out0 = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outputs[0].TypeSignature.Meta))

		out0 := out0.AssignmentElementGet(prgrm)

		out0Type = out0.Type
		if out0.Type == valuetypes.POINTER {
			out0Type = out0.PointerTargetType
		}

		outputIsSlice = out0.SliceTyped()

	} else if outputs[0].TypeSignature.Type == ast.TypeSliceAtomic || outputs[0].TypeSignature.Type == ast.TypePointerSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1320.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(outputs[0].TypeSignature.Meta)
		out0Type = valuetypes.Code(sliceDetails.Meta)
		outputIsSlice = true
	} else if outputs[0].TypeSignature.Type == ast.TypeStruct || outputs[0].TypeSignature.Type == ast.TypePointerStruct {
		out0Type = valuetypes.STRUCT

		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S1321.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(outputs[0].TypeSignature.Meta)
		fieldCount := len(structDetails.Fields)
		if fieldCount > 0 {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1322.
			fld := prgrm.CXArgFromArrayGet(structDetails.Fields[fieldCount-1])
			fld = fld.AssignmentElementGet(prgrm)
			outputIsSlice = fld.SliceTyped()

			out0Type = fld.Type
			if fld.Type == valuetypes.POINTER {
				out0Type = fld.PointerTargetType
			}
		}
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	sliceInputs := inputs[1:]
	sliceInputCount := valuetypes.IntToPtrCast(len(sliceInputs))

	if inp0Type != inp1Type || inp0Type != out0Type || !input0IsSlice || !outputIsSlice {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}

	var inputElementCount valuetypes.Pointer
	inputSliceOffset := valuetypes.PtrRead(prgrm.Memory, inputs[0].Offset)
	if inputSliceOffset != 0 && inputSliceOffset.Valid() {
		inputElementCount = ast.SliceLenGet(prgrm, inputSliceOffset)
	}

	// Preparing slice in case more memory is needed for the new element.
	elementSizeBytes := ast.DerefSizeSliceGet(prgrm, inputs[0].TypeSignature)
	outputSliceOffset := ast.SliceAppendResize(prgrm, inputs[0].FramePointer, outputs[0].TypeSignature, inputs[0].TypeSignature, elementSizeBytes, sliceInputCount)
	if prgrm.RuntimeFaultRaised() {
		return
	}

	// We need to update the address of the output and input, as the final offsets
	// could be on the heap and they could have been moved by the GC.

	for i, input := range sliceInputs {
		var inp *ast.CXArgument
		var inpType valuetypes.Code
		if input.TypeSignature.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1323.
			inp = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(input.TypeSignature.Meta))
			inpType = inp.Type
			if inp.Type == valuetypes.POINTER {
				inpType = inp.PointerTargetType
			}
		} else {
			inpType = input.TypeSignature.TypeGet(prgrm)
		}

		if inp0Type != inpType {
			ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
			return
		}
		if ast.CXTypeSignaturePassBy(prgrm, input.TypeSignature) == opcodetable.PassByReference {
			// append(ps, &x) appends the address of x.
			var obj [valuetypes.PointerSizeBytes]byte
			valuetypes.PtrWrite(obj[:], 0, ast.PointerOfAddress(prgrm, input.Offset))
			ast.SliceAppendWrite(prgrm, outputSliceOffset, obj[:], inputElementCount+valuetypes.IntToPtrCast(i))
		} else if inpType == valuetypes.STR && elementSizeBytes == valuetypes.PointerSizeBytes {
			// An array of str, as [][2]str appends, is copied whole below.
			var obj [valuetypes.PointerSizeBytes]byte
			valuetypes.PtrWrite(obj[:], 0, valuetypes.PtrRead(prgrm.Memory, input.Offset))
			ast.SliceAppendWrite(prgrm, outputSliceOffset, obj[:], inputElementCount+valuetypes.IntToPtrCast(i))
		} else {
			obj := valuetypes.SliceByteGet(prgrm.Memory, input.Offset, elementSizeBytes)
			ast.SliceAppendWrite(prgrm, outputSliceOffset, obj, inputElementCount+valuetypes.IntToPtrCast(i))
		}
	}

	outputs[0].PtrSet(prgrm, outputSliceOffset)
}

// TODO: Rework
func OpSliceResize(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var inpType, outType valuetypes.Code
	var inpIsSlice, outIsSlice bool
	if inputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1324.
		inp0 := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[0].TypeSignature.Meta))
		eltInp0 := inp0.AssignmentElementGet(prgrm)

		inpType = inp0.Type
		inpIsSlice = eltInp0.SliceTyped()
	} else if inputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1325.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(inputs[0].TypeSignature.Meta)

		inpType = valuetypes.Code(sliceDetails.Meta)
		inpIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	if outputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1326.
		out0 := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outputs[0].TypeSignature.Meta))
		outType = out0.Type
		outIsSlice = out0.AssignmentElementGet(prgrm).SliceTyped()
	} else if outputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1327.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(outputs[0].TypeSignature.Meta)

		outType = valuetypes.Code(sliceDetails.Meta)
		outIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	fp := inputs[0].FramePointer

	if inpType != outType || !inpIsSlice || !outIsSlice {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}

	elementCount, valid := opcodeIndexRead(prgrm, inputs[1])
	if !valid {
		return
	}
	outputSliceOffset := ast.SliceResize(prgrm, fp, outputs[0].TypeSignature, inputs[0].TypeSignature, elementCount, ast.DerefSizeSliceGet(prgrm, inputs[0].TypeSignature))
	if prgrm.RuntimeFaultRaised() {
		return
	}

	outputs[0].PtrSet(prgrm, outputSliceOffset)
}

// TODO: Rework
func OpSliceInsertElement(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var inp0Type, inp2Type, out0Type valuetypes.Code
	var inpIsSlice, outIsSlice bool
	if inputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1328.
		inp0 := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[0].TypeSignature.Meta))

		inp0Type = inp0.Type
		if inp0.Type == valuetypes.POINTER {
			inp0Type = inp0.PointerTargetType
		}

		inpIsSlice = inp0.SliceTyped()
	} else if inputs[0].TypeSignature.Type == ast.TypeAtomic || inputs[0].TypeSignature.Type == ast.TypePointerAtomic {
		inp0Type = valuetypes.Code(inputs[0].TypeSignature.Meta)

		inpIsSlice = false
	} else if inputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1329.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(inputs[0].TypeSignature.Meta)

		inp0Type = valuetypes.Code(sliceDetails.Meta)
		inpIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	if inputs[2].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1330.
		inp2 := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[2].TypeSignature.Meta))

		inp2Type = inp2.Type
		if inp2.Type == valuetypes.POINTER {
			inp2Type = inp2.PointerTargetType
		}
	} else {
		inp2Type = inputs[2].TypeSignature.TypeGet(prgrm)
	}

	if outputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1331.
		out0 := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outputs[0].TypeSignature.Meta))

		out0Type = out0.Type
		if out0.Type == valuetypes.POINTER {
			out0Type = out0.PointerTargetType
		}

		outIsSlice = out0.SliceTyped()
	} else if outputs[0].TypeSignature.Type == ast.TypeAtomic || outputs[0].TypeSignature.Type == ast.TypePointerAtomic {
		out0Type = valuetypes.Code(outputs[0].TypeSignature.Meta)

		outIsSlice = false
	} else if outputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1332.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(outputs[0].TypeSignature.Meta)

		out0Type = valuetypes.Code(sliceDetails.Meta)
		outIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	fp := inputs[0].FramePointer

	if inp0Type != inp2Type || inp0Type != out0Type || !inpIsSlice || !outIsSlice {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}

	index, valid := opcodeIndexRead(prgrm, inputs[1])
	if !valid {
		return
	}

	var outputSliceOffset valuetypes.Pointer
	if inp2Type == valuetypes.STR {
		var obj [valuetypes.PointerSizeBytes]byte
		valuetypes.PtrWrite(obj[:], 0, valuetypes.PtrRead(prgrm.Memory, inputs[2].Offset))
		outputSliceOffset = ast.SliceInsert(prgrm, fp, outputs[0].TypeSignature, inputs[0].TypeSignature, index, obj[:])
	} else {
		obj := inputs[2].BytesGet(prgrm)
		outputSliceOffset = ast.SliceInsert(prgrm, fp, outputs[0].TypeSignature, inputs[0].TypeSignature, index, obj)
	}
	if prgrm.RuntimeFaultRaised() {
		return
	}

	outputs[0].PtrSet(prgrm, outputSliceOffset)
}

// TODO: Rework
func OpSliceRemoveElement(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var inpType, outType valuetypes.Code
	var inpIsSlice, outIsSlice bool

	if inputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1333.
		inp0 := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[0].TypeSignature.Meta))

		inpType = inp0.Type
		inpIsSlice = inp0.AssignmentElementGet(prgrm).SliceTyped()
	} else if inputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1334.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(inputs[0].TypeSignature.Meta)

		inpType = valuetypes.Code(sliceDetails.Meta)
		inpIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	if outputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1335.
		out0 := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outputs[0].TypeSignature.Meta))

		outType = out0.Type
		outIsSlice = out0.AssignmentElementGet(prgrm).SliceTyped()
	} else if outputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1336.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(outputs[0].TypeSignature.Meta)

		outType = valuetypes.Code(sliceDetails.Meta)
		outIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	fp := inputs[0].FramePointer

	if inpType != outType || !inpIsSlice || !outIsSlice {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}

	index, valid := opcodeIndexRead(prgrm, inputs[1])
	if !valid {
		return
	}
	outputSliceOffset := ast.SliceRemove(prgrm, fp, inputs[0].TypeSignature, index, ast.DerefSizeSliceGet(prgrm, inputs[0].TypeSignature))
	if prgrm.RuntimeFaultRaised() {
		return
	}

	outputs[0].PtrSet(prgrm, outputSliceOffset)
}

func OpSliceCopy(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var dstType valuetypes.Code
	var dstSizeBytes valuetypes.Pointer
	var dstIsSlice bool
	if inputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1337.
		dstInput := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[0].TypeSignature.Meta))
		dstElem := dstInput.AssignmentElementGet(prgrm)

		dstType = dstInput.Type
		dstSizeBytes = dstElem.SizeBytes
		dstIsSlice = dstElem.SliceTyped()
	} else if inputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1338.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(inputs[0].TypeSignature.Meta)

		dstType = valuetypes.Code(sliceDetails.Meta)
		dstSizeBytes = valuetypes.Code(sliceDetails.Meta).Size()
		dstIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	var srcType valuetypes.Code
	var srcSizeBytes valuetypes.Pointer
	var srcIsSlice bool
	if inputs[1].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1339.
		srcInput := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[1].TypeSignature.Meta))
		srcElem := srcInput.AssignmentElementGet(prgrm)

		srcType = srcInput.Type
		srcSizeBytes = srcElem.SizeBytes
		srcIsSlice = srcElem.SliceTyped()
	} else if inputs[1].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1340.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(inputs[1].TypeSignature.Meta)

		srcType = valuetypes.Code(sliceDetails.Meta)
		srcSizeBytes = valuetypes.Code(sliceDetails.Meta).Size()
		srcIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	fp := inputs[0].FramePointer

	dstOffset := ast.SliceOffsetGet(prgrm, fp, inputs[0].TypeSignature)
	srcOffset := ast.SliceOffsetGet(prgrm, fp, inputs[1].TypeSignature)
	if prgrm.RuntimeFaultRaised() {
		return
	}

	if dstType != srcType || !dstIsSlice || !srcIsSlice || dstSizeBytes != srcSizeBytes {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}

	dst := ast.SliceElementsGet(prgrm, dstOffset, dstSizeBytes)
	src := ast.SliceElementsGet(prgrm, srcOffset, srcSizeBytes)

	var count valuetypes.Pointer
	if dstType == srcType {
		count = valuetypes.IntToPtrCast(copy(dst, src))
		if count%dstSizeBytes != 0 {
			ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeError)
			return
		}
	} else {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}

	if uint64(count/dstSizeBytes) > uint64(valuetypes.MaxInt32) {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidCast)
		return
	}
	outputs[0].I32Set(prgrm, int32(count/dstSizeBytes)) // TODO:PTR remove hardcode i32, should use ptr alias.
}

// opcodeIndexRead returns the i32 value as an index or length. A negative
// value raises CXRuntimeInvalidCast, as the cast to a pointer did, and is false.
func opcodeIndexRead(prgrm *ast.CXProgram, cxValue ast.CXValue) (valuetypes.Pointer, bool) {
	index := cxValue.I32Get(prgrm)
	if index < 0 {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidCast)
		return 0, false
	}
	return valuetypes.Pointer(index), true
}
