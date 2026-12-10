package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

type CXValue struct {
	// OBJMODEL: CXTypeSignatureGid, phase 5 #332.
	// Now a pointer at rest, site S0333.
	// VIOLATION VMSIZE-026: a pointer the handlers follow for the operand type, #418.
	TypeSignature *CXTypeSignature // TODO:PTR remove Arg/TypeSignature
	// OBJMODEL: CXExpressionGid, phase 5 #347.
	// Now a pointer at rest, site S0334.
	// VIOLATION VMSIZE-027: a pointer the jump opcodes follow to their deltas, #418.
	Expression   *CXExpression
	Type         valuetypes.Code
	Offset       valuetypes.Pointer
	SizeBytes    valuetypes.Pointer
	FramePointer valuetypes.Pointer // TODO:PTR remove FramePointer
}

func (cxValue *CXValue) BoolGet(prgrm *CXProgram) bool {
	return valuetypes.BoolRead(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) I8Get(prgrm *CXProgram) int8 {
	return valuetypes.I8Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) I16Get(prgrm *CXProgram) int16 {
	return valuetypes.I16Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) I32Get(prgrm *CXProgram) int32 {
	return valuetypes.I32Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) I64Get(prgrm *CXProgram) int64 {
	return valuetypes.I64Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) UI8Get(prgrm *CXProgram) uint8 {
	return valuetypes.UI8Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) UI16Get(prgrm *CXProgram) uint16 {
	return valuetypes.UI16Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) UI32Get(prgrm *CXProgram) uint32 {
	return valuetypes.UI32Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) UI64Get(prgrm *CXProgram) uint64 {
	return valuetypes.UI64Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) F32Get(prgrm *CXProgram) float32 {
	return valuetypes.F32Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) F64Get(prgrm *CXProgram) float64 {
	return valuetypes.F64Read(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) PtrGet(prgrm *CXProgram) valuetypes.Pointer {
	return valuetypes.PtrRead(prgrm.Memory, cxValue.Offset)
}

func (cxValue *CXValue) BytesGet(prgrm *CXProgram) []byte {
	return valuetypes.SliceByteGet(prgrm.Memory, cxValue.Offset, cxValue.SizeBytes)
}

// VIOLATION STRHOT-029: B, only the boundary opcodes use Go strings, #412.
// VIOLATION VMALLOC-003: a Go string copy of a str, for the boundary opcodes only, #407.
func (cxValue *CXValue) StrGet(prgrm *CXProgram) valuetypes.StrText {
	return valuetypes.StrRead(prgrm.Memory, cxValue.Offset)
}

// StrBytesGet returns the bytes of the str value, a view into prgrm.Memory
// without a copy. An allocation may give prgrm a new Memory, and the view then
// still holds the bytes it had.
// StrBytesGet returns the bytes of the str value names, nil for a null str. A
// str outside program memory raises RuntimeAddressInvalid and returns nil.
func (cxValue *CXValue) StrBytesGet(prgrm *CXProgram) []byte {
	memory := prgrm.Memory
	memorySizeBytes := uint64(len(memory))
	if uint64(cxValue.Offset)+uint64(valuetypes.PointerSizeBytes) > memorySizeBytes {
		RuntimeFaultRaise(prgrm, RuntimeAddressInvalid{})
		return nil
	}
	heapObjectAddress := valuetypes.PtrRead(memory, cxValue.Offset)
	if heapObjectAddress == 0 || !heapObjectAddress.Valid() {
		return nil
	}
	if uint64(heapObjectAddress)+uint64(valuetypes.ObjectHeaderSizeBytes) > memorySizeBytes {
		RuntimeFaultRaise(prgrm, RuntimeAddressInvalid{})
		return nil
	}
	objectSizeBytes := valuetypes.ObjectSizeRead(memory, heapObjectAddress)
	if objectSizeBytes < valuetypes.ObjectHeaderSizeBytes || uint64(heapObjectAddress)+uint64(objectSizeBytes) > memorySizeBytes {
		RuntimeFaultRaise(prgrm, RuntimeAddressInvalid{})
		return nil
	}
	return memory[heapObjectAddress+valuetypes.ObjectHeaderSizeBytes : heapObjectAddress+objectSizeBytes]
}

func (cxValue *CXValue) SliceI8Get(prgrm *CXProgram) []int8 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 1); mem != nil {
		return valuetypes.SliceI8Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceI16Get(prgrm *CXProgram) []int16 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 2); mem != nil {
		return valuetypes.SliceI16Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceI32Get(prgrm *CXProgram) []int32 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 4); mem != nil {
		return valuetypes.SliceI32Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceI64Get(prgrm *CXProgram) []int64 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 8); mem != nil {
		return valuetypes.SliceI64Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceUI8Get(prgrm *CXProgram) []uint8 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 1); mem != nil {
		return valuetypes.SliceUI8Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceUI16Get(prgrm *CXProgram) []uint16 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 2); mem != nil {
		return valuetypes.SliceUI16Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceUI32Get(prgrm *CXProgram) []uint32 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 4); mem != nil {
		return valuetypes.SliceUI32Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceUI64Get(prgrm *CXProgram) []uint64 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 8); mem != nil {
		return valuetypes.SliceUI64Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceF32Get(prgrm *CXProgram) []float32 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 4); mem != nil {
		return valuetypes.SliceF32Read(mem, 0)
	}
	return nil
}

func (cxValue *CXValue) SliceF64Get(prgrm *CXProgram) []float64 {
	if mem := SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), 8); mem != nil {
		return valuetypes.SliceF64Read(mem, 0)
	}
	return nil
}

// SliceBytesGet returns the bytes of the elements of the slice value.
func (cxValue *CXValue) SliceBytesGet(prgrm *CXProgram) []byte {
	elementSizeBytes := cxValue.SizeBytes
	if cxValue.TypeSignature != nil {
		elementSizeBytes = DerefSizeSliceGet(prgrm, cxValue.TypeSignature)
	}
	return SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, cxValue.Offset), elementSizeBytes)
}

func (cxValue *CXValue) BoolSet(prgrm *CXProgram, newValue bool) {
	valuetypes.BoolWrite(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) I8Set(prgrm *CXProgram, newValue int8) {
	valuetypes.I8Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) I16Set(prgrm *CXProgram, newValue int16) {
	valuetypes.I16Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) I32Set(prgrm *CXProgram, newValue int32) {
	valuetypes.I32Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) I64Set(prgrm *CXProgram, newValue int64) {
	valuetypes.I64Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) UI8Set(prgrm *CXProgram, newValue uint8) {
	valuetypes.UI8Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) UI16Set(prgrm *CXProgram, newValue uint16) {
	valuetypes.UI16Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) UI32Set(prgrm *CXProgram, newValue uint32) {
	valuetypes.UI32Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) UI64Set(prgrm *CXProgram, newValue uint64) {
	valuetypes.UI64Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) F32Set(prgrm *CXProgram, newValue float32) {
	valuetypes.F32Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) F64Set(prgrm *CXProgram, newValue float64) {
	valuetypes.F64Write(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) PtrSet(prgrm *CXProgram, newValue valuetypes.Pointer) {
	valuetypes.PtrWrite(prgrm.Memory, cxValue.Offset, newValue)
}

func (cxValue *CXValue) BytesSet(prgrm *CXProgram, newValue []byte) {
	valuetypes.SliceByteWrite(prgrm.Memory, cxValue.Offset, newValue)
}

// GCREACH: allocates a str object, which adds to the GC pressure,
// see docs/GarbageCollector.md.
// VIOLATION STRHOT-030: B, only the boundary opcodes use Go strings, #412.
func (cxValue *CXValue) StrSet(prgrm *CXProgram, newValue valuetypes.StrText) {
	StrAllocateAt(prgrm, cxValue.Offset, newValue)
}

// StrBytesSet writes a new str holding data, which may be a view into
// prgrm.Memory.
// GCREACH: allocates a str object, which adds to the GC pressure,
// see docs/GarbageCollector.md.
func (cxValue *CXValue) StrBytesSet(prgrm *CXProgram, newValue []byte) {
	StrBytesAllocateAt(prgrm, cxValue.Offset, newValue, nil)
}

// StrConcatSet writes a new str holding first followed by second, either of
// which may be a view into prgrm.Memory.
// GCREACH: allocates a str object, which adds to the GC pressure,
// see docs/GarbageCollector.md.
func (cxValue *CXValue) StrConcatSet(prgrm *CXProgram, first []byte, second []byte) {
	StrBytesAllocateAt(prgrm, cxValue.Offset, first, second)
}
