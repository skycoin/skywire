//go:build !ptr64

package valuetypes

type Pointer uint32

const PointerSize = UI32Size
const InvalidPointer = Pointer(MaxUint32)

func PtrToIntCast(pointer Pointer) int {
	panicIf(int64(pointer) > int64(MaxInt), CXRuntimeInvalidCast)
	return int(pointer)
}

func PtrToI32Cast(pointer Pointer) int32 {
	panicIf(int64(pointer) > int64(MaxInt32), CXRuntimeInvalidCast)
	return int32(pointer)
}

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

func I32ToPtrCast(integer int32) Pointer {
	panicIf(integer < 0, CXRuntimeInvalidCast)
	return Pointer(integer)
}

func I64ToPtrCast(integer int64) Pointer {
	panicIf(integer < 0, CXRuntimeInvalidCast)
	return Pointer(integer)
}

func UI64ToPtrCast(integer uint64) Pointer {
	panicIf(integer > uint64(InvalidPointer), CXRuntimeInvalidCast)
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
	return Pointer(UI32Read(memory, offset))
}

func PtrWrite(memory []byte, offset Pointer, pointer Pointer) {
	UI32Write(memory, offset, PtrToUI32Cast(pointer))
}
