package ast

import (
	"encoding/binary"
	"errors"
	"math"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// serializeEncoder appends the primitives of the serialized form to a byte
// slice. Signed integers are zigzag varints and unsigned ones uvarints.
type serializeEncoder struct {
	serializeEncoderBytes []byte
}

func (encoder *serializeEncoder) serializeEncoderInt(encoded int64) {
	encoder.serializeEncoderBytes = binary.AppendVarint(encoder.serializeEncoderBytes, encoded)
}

func (encoder *serializeEncoder) serializeEncoderUint(encoded uint64) {
	encoder.serializeEncoderBytes = binary.AppendUvarint(encoder.serializeEncoderBytes, encoded)
}

func (encoder *serializeEncoder) serializeEncoderBool(encoded bool) {
	if encoded {
		encoder.serializeEncoderBytes = append(encoder.serializeEncoderBytes, 1)
	} else {
		encoder.serializeEncoderBytes = append(encoder.serializeEncoderBytes, 0)
	}
}

func (encoder *serializeEncoder) serializeEncoderPointer(encoded valuetypes.Pointer) {
	encoder.serializeEncoderUint(uint64(encoded))
}

// serializeEncoderLength writes the length of a slice or map, -1 for nil, so
// that nil and empty stay apart.
func (encoder *serializeEncoder) serializeEncoderLength(elementCount int, nilValue bool) {
	if nilValue {
		encoder.serializeEncoderInt(-1)
		return
	}
	encoder.serializeEncoderInt(int64(elementCount))
}

func (encoder *serializeEncoder) serializeEncoderByteSlice(encoded []byte) {
	encoder.serializeEncoderLength(len(encoded), encoded == nil)
	encoder.serializeEncoderBytes = append(encoder.serializeEncoderBytes, encoded...)
}

func (encoder *serializeEncoder) serializeEncoderInts(values []int) {
	encoder.serializeEncoderLength(len(values), values == nil)
	for _, encoded := range values {
		encoder.serializeEncoderInt(int64(encoded))
	}
}

func (encoder *serializeEncoder) serializeEncoderPointers(values []valuetypes.Pointer) {
	encoder.serializeEncoderLength(len(values), values == nil)
	for _, encoded := range values {
		encoder.serializeEncoderPointer(encoded)
	}
}

// serializeEncoderSection writes the bytes body appends as one section, its
// byte length first, so that a reader can find each section.
func (encoder *serializeEncoder) serializeEncoderSection(body func(section *serializeEncoder) error) error {
	var section serializeEncoder
	if err := body(&section); err != nil {
		return err
	}
	encoder.serializeEncoderUint(uint64(len(section.serializeEncoderBytes)))
	encoder.serializeEncoderBytes = append(encoder.serializeEncoderBytes, section.serializeEncoderBytes...)
	return nil
}

// errSerializeTruncated is the error for bytes that end inside a value.
var errSerializeTruncated = errors.New("serialized program is truncated")

// serializeDecoder reads what serializeEncoder wrote. The first error sticks,
// and every later read returns a zero value, so a caller checks once at the
// end of a section. No read panics on malformed bytes.
type serializeDecoder struct {
	serializeDecoderBytes    []byte
	serializeDecoderPosition int
	serializeDecoderError    error
}

func (decoder *serializeDecoder) serializeDecoderFail(err error) {
	if decoder.serializeDecoderError == nil {
		decoder.serializeDecoderError = err
	}
}

func (decoder *serializeDecoder) serializeDecoderFailWith(failure serializeFailure, operands ...interface{}) {
	decoder.serializeDecoderFail(serializeMalformedError{failure, serializeNameNone, operands})
}

func (decoder *serializeDecoder) serializeDecoderFailNamed(failure serializeFailure, subject serializeName, operands ...interface{}) {
	decoder.serializeDecoderFail(serializeMalformedError{failure, subject, operands})
}

func (decoder *serializeDecoder) serializeDecoderRemaining() int {
	return len(decoder.serializeDecoderBytes) - decoder.serializeDecoderPosition
}

func (decoder *serializeDecoder) serializeDecoderInt() int64 {
	if decoder.serializeDecoderError != nil {
		return 0
	}
	decoded, n := binary.Varint(decoder.serializeDecoderBytes[decoder.serializeDecoderPosition:])
	if n <= 0 {
		decoder.serializeDecoderFail(errSerializeTruncated)
		return 0
	}
	decoder.serializeDecoderPosition += n
	return decoded
}

func (decoder *serializeDecoder) serializeDecoderUint() uint64 {
	if decoder.serializeDecoderError != nil {
		return 0
	}
	decoded, n := binary.Uvarint(decoder.serializeDecoderBytes[decoder.serializeDecoderPosition:])
	if n <= 0 {
		decoder.serializeDecoderFail(errSerializeTruncated)
		return 0
	}
	decoder.serializeDecoderPosition += n
	return decoded
}

// serializeDecoderIntRange reads a signed integer and fails unless it is in
// minimum to maximum.
func (decoder *serializeDecoder) serializeDecoderIntRange(minimum int64, maximum int64, subject serializeName) int64 {
	decoded := decoder.serializeDecoderInt()
	if decoded < minimum || decoded > maximum {
		decoder.serializeDecoderFailNamed(serializeFailureRange, subject, decoded, minimum, maximum)
		return 0
	}
	return decoded
}

func (decoder *serializeDecoder) serializeDecoderIntValue() int {
	return int(decoder.serializeDecoderIntRange(math.MinInt, math.MaxInt, serializeNameInteger))
}

func (decoder *serializeDecoder) serializeDecoderUint32() uint32 {
	decoded := decoder.serializeDecoderUint()
	if decoded > math.MaxUint32 {
		decoder.serializeDecoderFailWith(serializeFailureUint32, decoded)
		return 0
	}
	return uint32(decoded)
}

func (decoder *serializeDecoder) serializeDecoderBool() bool {
	if decoder.serializeDecoderError != nil {
		return false
	}
	if decoder.serializeDecoderRemaining() < 1 {
		decoder.serializeDecoderFail(errSerializeTruncated)
		return false
	}
	decoded := decoder.serializeDecoderBytes[decoder.serializeDecoderPosition]
	decoder.serializeDecoderPosition++
	if decoded > 1 {
		decoder.serializeDecoderFailWith(serializeFailureBool, decoded)
		return false
	}
	return decoded == 1
}

func (decoder *serializeDecoder) serializeDecoderPointer() valuetypes.Pointer {
	decoded := decoder.serializeDecoderUint()
	if decoded > uint64(valuetypes.InvalidPointer) {
		decoder.serializeDecoderFailWith(serializeFailurePointer, decoded, valuetypes.PointerSizeBytes)
		return 0
	}
	return valuetypes.Pointer(decoded)
}

// serializeDecoderLength reads a length written by serializeEncoderLength and
// returns -1 for nil. Each element takes at least elementSizeMinBytes bytes, so a
// length the remaining bytes cannot hold fails before anything is allocated.
func (decoder *serializeDecoder) serializeDecoderLength(elementSizeMinBytes int) int {
	elementCount := decoder.serializeDecoderInt()
	if decoder.serializeDecoderError != nil {
		return 0
	}
	if elementCount < -1 || elementCount > int64(decoder.serializeDecoderRemaining()/elementSizeMinBytes) {
		decoder.serializeDecoderFailWith(serializeFailureLength, elementCount, decoder.serializeDecoderRemaining())
		return 0
	}
	return int(elementCount)
}

func (decoder *serializeDecoder) serializeDecoderByteSlice() []byte {
	elementCount := decoder.serializeDecoderLength(1)
	if elementCount < 0 {
		return nil
	}
	decoded := make([]byte, elementCount)
	copy(decoded, decoder.serializeDecoderBytes[decoder.serializeDecoderPosition:])
	decoder.serializeDecoderPosition += elementCount
	return decoded
}

func (decoder *serializeDecoder) serializeDecoderInts() []int {
	elementCount := decoder.serializeDecoderLength(1)
	if elementCount < 0 {
		return nil
	}
	values := make([]int, elementCount)
	for i := range values {
		values[i] = decoder.serializeDecoderIntValue()
	}
	return values
}

func (decoder *serializeDecoder) serializeDecoderPointers() []valuetypes.Pointer {
	elementCount := decoder.serializeDecoderLength(1)
	if elementCount < 0 {
		return nil
	}
	values := make([]valuetypes.Pointer, elementCount)
	for i := range values {
		values[i] = decoder.serializeDecoderPointer()
	}
	return values
}

// serializeDecoderSection reads one section written by serializeEncoderSection
// with body, which must read all of it.
func (decoder *serializeDecoder) serializeDecoderSection(subject serializeName, body func(section *serializeDecoder)) {
	sectionSizeBytes := decoder.serializeDecoderUint()
	if decoder.serializeDecoderError != nil {
		return
	}
	if sectionSizeBytes > uint64(decoder.serializeDecoderRemaining()) {
		decoder.serializeDecoderFail(errSerializeTruncated)
		return
	}
	end := decoder.serializeDecoderPosition + int(sectionSizeBytes)
	section := serializeDecoder{serializeDecoderBytes: decoder.serializeDecoderBytes[decoder.serializeDecoderPosition:end]}
	body(&section)
	decoder.serializeDecoderPosition = end
	switch {
	case section.serializeDecoderError != nil:
		decoder.serializeDecoderFail(serializeSectionError{subject, section.serializeDecoderError})
	case section.serializeDecoderRemaining() != 0:
		decoder.serializeDecoderFailNamed(serializeFailureSectionLeftOver, subject, section.serializeDecoderRemaining())
	}
}

func deserializeUint8(decoder *serializeDecoder) uint8 {
	decoded := decoder.serializeDecoderUint()
	if decoded > math.MaxUint8 {
		decoder.serializeDecoderFailWith(serializeFailureUint8, decoded)
		return 0
	}
	return uint8(decoded)
}
