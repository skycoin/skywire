package ast

import (
	"errors"
	"math"
)

// errSerializeTruncated is the error for bytes that end inside a value.
var errSerializeTruncated = errors.New("serialized program is truncated")

func deserializeUint8(decoder *serializeDecoder) uint8 {
	decoded := decoder.serializeDecoderUint()
	if decoded > math.MaxUint8 {
		decoder.serializeDecoderFailWith(serializeFailureUint8, decoded)
		return 0
	}
	return uint8(decoded)
}
