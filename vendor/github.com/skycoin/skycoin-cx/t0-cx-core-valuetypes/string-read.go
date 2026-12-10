package valuetypes

// StrText is a Go copy of the bytes of a CX str value, for the opcodes at
// the Go boundary only.
type StrText string

// VIOLATION STRHOT-011: B, only the boundary opcodes use Go strings, #412.
// VIOLATION VMALLOC-003: a Go string copy of a str, for the boundary opcodes only, #407.
func StrRead(memory []byte, offset Pointer) StrText {
	strText := StrText(ObjectRead(memory, offset))
	return strText
}

// StrBytesRead returns the bytes of the str whose pointer is at offset, a
// view into memory without a copy. The empty str is nil.
func StrBytesRead(memory []byte, offset Pointer) []byte {
	return ObjectRead(memory, offset)
}

func StrSizeRead(memory []byte, offset Pointer) Pointer {
	heapOffset := PtrRead(memory, offset)
	if heapOffset > 0 && heapOffset.Valid() {
		return ObjectSizeRead(memory, heapOffset) - ObjectHeaderSizeBytes
	}
	return 0
}
