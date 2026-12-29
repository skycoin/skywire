package reflecttable

import (
	"bytes"
	"encoding/binary"
	"math"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// The encoding of the serialize library, sys/serialize (decision D150). A
// scalar is its bytes, little endian, a str the 8 byte value of its slot, a
// struct its fields in order with no padding, an array its elements, and a
// slice a 4 byte element count then its elements. A pointer or a function
// does not encode.
const (
	SerializeStrSizeInBytes        = 8
	SerializeSliceCountSizeInBytes = 4
)

// serializeDepthLimit bounds the nesting of the types a walk follows, so a
// slice that holds itself fails rather than recursing without end.
const serializeDepthLimit = 32

// typeNameStrText and typeNameBoolText are the type names typeNamed looks for.
var (
	typeNameStrText  = [...]byte{'s', 't', 'r'}
	typeNameBoolText = [...]byte{'b', 'o', 'o', 'l'}
)

// serializeFailed is the result of a walk that cannot encode or decode.
const serializeFailed = -1

// typeRecordWord returns word field of type number index, which TypeIndex
// or a field record gave.
func typeRecordWord(table []byte, index int32, field int) int32 {
	return record(table, HeaderTypesOffset, index, TypeWordCount, field)
}

// typeRecordValid reports whether index is a type number of table.
func typeRecordValid(table []byte, index int32) bool {
	return index >= 0 && index < word(table, HeaderTypeCount)
}

// typeNamed reports whether type number index is named text, which tells
// str and bool from the other scalars of their size.
func typeNamed(table []byte, index int32, text []byte) bool {
	nameIndex := typeRecordWord(table, index, TypeName)
	if nameIndex < 0 || nameIndex >= word(table, HeaderTypeNameCount) {
		return false
	}
	offset := int64(word(table, HeaderNameBytesOffset)) + int64(record(table, HeaderTypeNamesOffset, nameIndex, NameWordCount, 0))
	nameSizeBytes := int64(record(table, HeaderTypeNamesOffset, nameIndex, NameWordCount, 1))
	return nameSizeBytes == int64(len(text)) && offset >= 0 && offset+nameSizeBytes <= int64(len(table)) && bytes.Equal(table[offset:offset+nameSizeBytes], text)
}

// TypeEncodedSizeInBytesGet returns the encoded size of a value of
// type, -1 for no type, a type that does not encode, or one with a slice,
// whose size depends on the value.
func TypeEncodedSizeInBytesGet(table []byte, typeGid int64) int32 {
	index, found := TypeIndex(table, typeGid)
	if !found {
		return serializeFailed
	}
	encodedSizeBytes := serializeSize(table, index, 0)
	if encodedSizeBytes < 0 || encodedSizeBytes > math.MaxInt32 {
		return serializeFailed
	}
	return int32(encodedSizeBytes)
}

func serializeSize(table []byte, index int32, depth int) int64 {
	if depth > serializeDepthLimit || !typeRecordValid(table, index) {
		return serializeFailed
	}
	switch typeRecordWord(table, index, TypeKind) {
	case KindScalar:
		if typeNamed(table, index, typeNameStrText[:]) {
			return SerializeStrSizeInBytes
		}
		if typeSizeBytes := typeRecordWord(table, index, TypeSizeBytes); typeSizeBytes > 0 {
			return int64(typeSizeBytes)
		}
	case KindStruct:
		first := typeRecordWord(table, index, TypeFieldFirst)
		count := typeRecordWord(table, index, TypeFieldCount)
		total := int64(0)
		for ordinal := int32(0); ordinal < count; ordinal++ {
			fieldSizeBytes := serializeSize(table, record(table, HeaderFieldsOffset, first+ordinal, FieldWordCount, FieldType), depth+1)
			if fieldSizeBytes < 0 {
				return serializeFailed
			}
			if total += fieldSizeBytes; total > math.MaxInt32 {
				return serializeFailed
			}
		}
		return total
	case KindArray:
		elementCount := typeRecordWord(table, index, TypeElementCount)
		elementSizeBytes := serializeSize(table, typeRecordWord(table, index, TypeElement), depth+1)
		if elementSizeBytes < 0 || elementCount < 0 || int64(elementCount)*elementSizeBytes > math.MaxInt32 {
			return serializeFailed
		}
		return int64(elementCount) * elementSizeBytes
	}
	return serializeFailed
}

// serializeWalk is one encode or decode of a value. memory is all of
// program memory, where a slice points; buffer the encoded bytes and at the
// next of them. A decode with write false only checks the buffer.
type serializeWalk struct {
	walkTable  []byte
	walkMemory []byte
	walkBuffer []byte
	walkAt     int
	walkDecode bool
	walkWrite  bool
}

// ValueEncode encodes valueMemory, the bytes of a value of type, into
// buffer and returns the bytes written, -1 when buffer is short or the type
// does not encode.
func ValueEncode(table []byte, memory []byte, valueMemory []byte, typeGid int64, buffer []byte) int32 {
	walk := serializeWalk{walkTable: table, walkMemory: memory, walkBuffer: buffer}
	return walk.serializeRun(valueMemory, typeGid)
}

// ValueDecode decodes buffer into valueMemory, the bytes of a value of
// type, and returns the bytes read, -1 when buffer is short or bad. A bad
// buffer leaves valueMemory as it was.
func ValueDecode(table []byte, memory []byte, buffer []byte, valueMemory []byte, typeGid int64) int32 {
	walk := serializeWalk{walkTable: table, walkMemory: memory, walkBuffer: buffer, walkDecode: true}
	if walk.serializeRun(valueMemory, typeGid) < 0 {
		return serializeFailed
	}
	walk.walkAt, walk.walkWrite = 0, true
	return walk.serializeRun(valueMemory, typeGid)
}

func (walk *serializeWalk) serializeRun(valueMemory []byte, typeGid int64) int32 {
	index, found := TypeIndex(walk.walkTable, typeGid)
	if !found || int64(typeRecordWord(walk.walkTable, index, TypeSizeBytes)) > int64(len(valueMemory)) {
		return serializeFailed
	}
	if !walk.serializeValue(valueMemory, index, 0) || walk.walkAt > math.MaxInt32 {
		return serializeFailed
	}
	return int32(walk.walkAt)
}

// serializeBytes returns the next sizeBytes bytes of the buffer, false when it
// is short.
func (walk *serializeWalk) serializeBytes(sizeBytes int) ([]byte, bool) {
	if sizeBytes > len(walk.walkBuffer)-walk.walkAt {
		return nil, false
	}
	encoded := walk.walkBuffer[walk.walkAt : walk.walkAt+sizeBytes]
	walk.walkAt += sizeBytes
	return encoded, true
}

// serializeValue encodes or decodes valueMemory, of type number index.
func (walk *serializeWalk) serializeValue(valueMemory []byte, index int32, depth int) bool {
	table := walk.walkTable
	if depth > serializeDepthLimit || !typeRecordValid(table, index) {
		return false
	}
	valueSizeBytes := int64(typeRecordWord(table, index, TypeSizeBytes))
	if valueSizeBytes <= 0 || valueSizeBytes > int64(len(valueMemory)) {
		return false
	}
	valueMemory = valueMemory[:valueSizeBytes]
	switch typeRecordWord(table, index, TypeKind) {
	case KindScalar:
		if typeNamed(table, index, typeNameStrText[:]) {
			return walk.serializeString(valueMemory)
		}
		encoded, found := walk.serializeBytes(len(valueMemory))
		if !found {
			return false
		}
		switch {
		case !walk.walkDecode:
			copy(encoded, valueMemory)
		case len(valueMemory) == int(valuetypes.BoolSizeBytes) && typeNamed(table, index, typeNameBoolText[:]) && encoded[0] > 1:
			return false
		case walk.walkWrite:
			copy(valueMemory, encoded)
		}
		return true
	case KindStruct:
		first := typeRecordWord(table, index, TypeFieldFirst)
		count := typeRecordWord(table, index, TypeFieldCount)
		for ordinal := int32(0); ordinal < count; ordinal++ {
			fieldType := record(table, HeaderFieldsOffset, first+ordinal, FieldWordCount, FieldType)
			offset := int64(record(table, HeaderFieldsOffset, first+ordinal, FieldWordCount, FieldOffset))
			if !typeRecordValid(table, fieldType) || offset < 0 || offset > valueSizeBytes {
				return false
			}
			if !walk.serializeValue(valueMemory[offset:], fieldType, depth+1) {
				return false
			}
		}
		return true
	case KindArray:
		return walk.serializeElements(valueMemory, typeRecordWord(table, index, TypeElement), int64(typeRecordWord(table, index, TypeElementCount)), depth)
	case KindSlice:
		return walk.serializeSlice(valueMemory, typeRecordWord(table, index, TypeElement), depth)
	}
	return false
}

// serializeElements encodes or decodes count elements of type number
// element, one after the other in elements.
func (walk *serializeWalk) serializeElements(elements []byte, element int32, count int64, depth int) bool {
	if !typeRecordValid(walk.walkTable, element) {
		return false
	}
	elementSizeBytes := int64(typeRecordWord(walk.walkTable, element, TypeSizeBytes))
	if elementSizeBytes <= 0 || count < 0 || count*elementSizeBytes > int64(len(elements)) {
		return false
	}
	for i := int64(0); i < count; i++ {
		if !walk.serializeValue(elements[i*elementSizeBytes:], element, depth+1) {
			return false
		}
	}
	return true
}

// serializeString encodes the str slot valueMemory as 8 bytes, or decodes 8 bytes
// into it. A decode takes 0 or the address of an object in memory.
func (walk *serializeWalk) serializeString(valueMemory []byte) bool {
	encoded, found := walk.serializeBytes(SerializeStrSizeInBytes)
	if !found {
		return false
	}
	if !walk.walkDecode {
		binary.LittleEndian.PutUint64(encoded, uint64(valuetypes.PtrRead(valueMemory, 0)))
		return true
	}
	address := binary.LittleEndian.Uint64(encoded)
	if address != 0 && !serializeObjectValid(walk.walkMemory, address) {
		return false
	}
	if walk.walkWrite {
		valuetypes.PtrWrite(valueMemory, 0, valuetypes.Pointer(address))
	}
	return true
}

// serializeObjectValid reports whether a heap object starts at address and
// ends inside memory, by the size in its header.
func serializeObjectValid(memory []byte, address uint64) bool {
	const header = uint64(valuetypes.ObjectHeaderSizeBytes)
	if address >= uint64(valuetypes.InvalidPointer) || address+header > uint64(len(memory)) {
		return false
	}
	objectSizeBytes := uint64(valuetypes.PtrRead(memory, valuetypes.Pointer(address+header)-valuetypes.PointerSizeBytes))
	return objectSizeBytes >= header && address+objectSizeBytes <= uint64(len(memory))
}

// serializeSlice encodes the slice whose pointer is valueMemory as its count and
// elements, or decodes them into it. A decode needs a slice with room for
// the count and sets its length.
func (walk *serializeWalk) serializeSlice(valueMemory []byte, element int32, depth int) bool {
	memory := walk.walkMemory
	address := uint64(valuetypes.PtrRead(valueMemory, 0))
	const lengthAt = uint64(valuetypes.ObjectHeaderSizeBytes) + uint64(valuetypes.PointerSizeBytes)
	const elementsAt = uint64(valuetypes.ObjectHeaderSizeBytes) + uint64(opcodetable.SliceHeaderSizeBytes)
	capacity, elementCount := uint64(0), uint64(0)
	if address != 0 {
		if !serializeObjectValid(memory, address) || address+elementsAt > uint64(len(memory)) {
			return false
		}
		capacity = uint64(valuetypes.PtrRead(memory, valuetypes.Pointer(address)+valuetypes.ObjectHeaderSizeBytes))
		elementCount = uint64(valuetypes.PtrRead(memory, valuetypes.Pointer(address+lengthAt)))
	}
	encoded, found := walk.serializeBytes(SerializeSliceCountSizeInBytes)
	if !found {
		return false
	}
	if !walk.walkDecode {
		if elementCount > math.MaxInt32 {
			return false
		}
		binary.LittleEndian.PutUint32(encoded, uint32(elementCount))
	} else {
		elementCount = uint64(binary.LittleEndian.Uint32(encoded))
		if elementCount > capacity {
			return false
		}
		if walk.walkWrite && address != 0 {
			valuetypes.PtrWrite(memory, valuetypes.Pointer(address+lengthAt), valuetypes.Pointer(elementCount))
		}
	}
	if elementCount == 0 {
		return true
	}
	return walk.serializeElements(memory[address+elementsAt:], element, int64(elementCount), depth)
}
