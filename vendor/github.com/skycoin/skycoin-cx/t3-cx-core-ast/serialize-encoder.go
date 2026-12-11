package ast

import (
	"encoding/binary"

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
