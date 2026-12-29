//go:build !ptr64

package valuetypes

type Pointer uint32

const PointerSizeBytes = UI32SizeBytes
const InvalidPointer = Pointer(MaxUint32)

func PtrToUI32Cast(pointer Pointer) uint32 {
	return uint32(pointer)
}

func PtrToUI64Cast(pointer Pointer) uint64 {
	return uint64(pointer)
}

func IntToPtrCast(integer int) Pointer {
	panicIf(integer < 0 || int64(integer) > int64(InvalidPointer), CXRuntimeInvalidCast)
	return Pointer(integer)
}

// F32ToPtrCast gives InvalidPointer, the largest size, for a value out of range.
func F32ToPtrCast(floatingPoint float32) Pointer {
	if !(floatingPoint >= 0 && floatingPoint < float32(InvalidPointer)) {
		return InvalidPointer
	}
	return Pointer(floatingPoint)
}

// F64ToPtrCast gives InvalidPointer, the largest size, for a value out of range.
func F64ToPtrCast(floatingPoint float64) Pointer {
	if !(floatingPoint >= 0 && floatingPoint < float64(InvalidPointer)) {
		return InvalidPointer
	}
	return Pointer(floatingPoint)
}

func PtrRead(memory []byte, offset Pointer) Pointer {
	return Pointer(UI32Read(memory, offset))
}

func PtrWrite(memory []byte, offset Pointer, pointer Pointer) {
	UI32Write(memory, offset, PtrToUI32Cast(pointer))
}
