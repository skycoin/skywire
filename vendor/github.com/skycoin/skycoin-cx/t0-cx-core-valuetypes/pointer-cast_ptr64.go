//go:build ptr64

package valuetypes

type Pointer uint64

const PointerSizeBytes = UI64SizeBytes
const InvalidPointer = Pointer(MaxUint64)

func PtrToUI32Cast(pointer Pointer) uint32 {
	panicIf(uint64(pointer) > uint64(MaxUint32), CXRuntimeInvalidCast)
	return uint32(pointer)
}

func PtrToUI64Cast(pointer Pointer) uint64 {
	return uint64(pointer)
}

func IntToPtrCast(integer int) Pointer {
	panicIf(integer < 0 || uint64(integer) > uint64(InvalidPointer), CXRuntimeInvalidCast)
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
	return Pointer(UI64Read(memory, offset))
}

func PtrWrite(memory []byte, offset Pointer, pointer Pointer) {
	UI64Write(memory, offset, PtrToUI64Cast(pointer))
}
