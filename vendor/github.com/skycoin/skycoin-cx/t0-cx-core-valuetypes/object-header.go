package valuetypes

//"fmt"

// TODO: rewrite api
// TODO: cleanup object size mess: object size == object data size + ObjectHeaderSizeBytes.

const MarkSizeBytes = Pointer(1)
const ForwardingAddressSizeBytes = PointerSizeBytes
const ObjectGCHeaderSizeBytes = MarkSizeBytes + ForwardingAddressSizeBytes

const ObjectSizeFieldBytes = PointerSizeBytes
const ObjectHeaderSizeBytes = ObjectGCHeaderSizeBytes + ObjectSizeFieldBytes

func ObjectHeaderGet(memory []byte, offset Pointer) []byte {
	return memory[offset : offset+ObjectHeaderSizeBytes]
}

func ObjectPayloadGet(memory []byte, offset Pointer, sizeBytes Pointer) []byte {
	offset += ObjectHeaderSizeBytes
	return memory[offset : offset+sizeBytes]
}

func ObjectSizeCompute(payload []byte) Pointer {
	return IntToPtrCast(len(payload)) + ObjectHeaderSizeBytes
}

func ObjectForwardingAddressRead(memory []byte, offset Pointer) Pointer {
	return PtrRead(memory, offset+MarkSizeBytes)
}

func ObjectSizeRead(memory []byte, offset Pointer) Pointer {
	return PtrRead(memory, offset+ObjectHeaderSizeBytes-ObjectSizeFieldBytes)
}

func ObjectSizeWrite(memory []byte, offset Pointer, sizeBytes Pointer) {
	PtrWrite(memory, offset+ObjectHeaderSizeBytes-ObjectSizeFieldBytes, sizeBytes)
}

func ObjectForwardingAddressWrite(memory []byte, offset Pointer, address Pointer) {
	PtrWrite(memory, offset+MarkSizeBytes, address)
}

func ObjectMake(payload []byte) []byte {
	objectSizeBytes := ObjectSizeCompute(payload)
	obj := make([]byte, objectSizeBytes)
	//fmt.Printf("MAKE_OBJ SIZE %d, LEN_DATA %d, LEN_OBJ %d\n", size, len(data), len(obj))
	ObjectPayloadWrite(obj, 0, objectSizeBytes, payload)
	return obj
}

func ObjectPayloadWrite(memory []byte, offset Pointer, sizeBytes Pointer, obj []byte) {
	//size := IntToPtrCast(len(obj))
	ObjectSizeWrite(memory, offset, sizeBytes)
	SliceByteWrite(memory, offset+ObjectHeaderSizeBytes, obj)
}

func ObjectPayloadRead(memory []byte, offset Pointer) []byte {
	sizeBytes := ObjectSizeRead(memory, offset)
	sizeBytes -= ObjectHeaderSizeBytes
	obj := SliceByteGet(memory, offset+ObjectHeaderSizeBytes, sizeBytes)
	return obj
}

func ObjectRead(memory []byte, offset Pointer) []byte {
	heapOffset := PtrRead(memory, offset)
	if heapOffset != 0 && heapOffset.Valid() {
		obj := ObjectPayloadRead(memory, heapOffset)
		return obj
	}
	return nil
}
