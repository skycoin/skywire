//go:build ptr64

package valuetypes

type Pointer uint64

const PointerSize = UI64Size
const InvalidPointer = Pointer(MaxUint64)

func PtrToIntCast(pointer Pointer) int {
	panicIf(uint64(pointer) > uint64(MaxInt), CXRuntimeInvalidCast)
	return int(pointer)
}

func PtrToI32Cast(pointer Pointer) int32 {
	panicIf(uint64(pointer) > uint64(MaxInt32), CXRuntimeInvalidCast)
	return int32(pointer)
}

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

func I32ToPtrCast(integer int32) Pointer {
	panicIf(integer < 0, CXRuntimeInvalidCast)
	return Pointer(integer)
}

func I64ToPtrCast(integer int64) Pointer {
	panicIf(integer < 0, CXRuntimeInvalidCast)
	return Pointer(integer)
}

func UI64ToPtrCast(integer uint64) Pointer {
	return Pointer(integer)
}

func F32ToPtrCast(floatingPoint float32) Pointer {
	panicIf(floatingPoint < 0 || uint64(floatingPoint) > uint64(InvalidPointer), CXRuntimeInvalidCast)
	return Pointer(floatingPoint)
}

func F64ToPtrCast(floatingPoint float64) Pointer {
	panicIf(floatingPoint < 0 || uint64(floatingPoint) > uint64(InvalidPointer), CXRuntimeInvalidCast)
	return Pointer(floatingPoint)
}

func PtrRead(memory []byte, offset Pointer) Pointer {
	return Pointer(UI64Read(memory, offset))
}

func PtrWrite(memory []byte, offset Pointer, pointer Pointer) {
	UI64Write(memory, offset, PtrToUI64Cast(pointer))
}
