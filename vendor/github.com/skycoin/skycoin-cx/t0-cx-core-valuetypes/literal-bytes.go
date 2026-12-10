package valuetypes

import "math"

// LiteralBytes returns the little endian bytes of a bool, sized integer or
// float literal, the bytes skycoin/src/cipher/encoder.Serialize wrote for
// it before the compiler stopped importing it.
func LiteralBytes[T bool | int8 | uint8 | int16 | uint16 | int32 | uint32 | int64 | uint64 | float32 | float64](literal T) []byte {
	var bits uint64
	var sizeBytes int
	switch v := any(literal).(type) {
	case bool:
		if v {
			bits = 1
		}
		sizeBytes = 1
	case int8:
		bits, sizeBytes = uint64(uint8(v)), 1
	case uint8:
		bits, sizeBytes = uint64(v), 1
	case int16:
		bits, sizeBytes = uint64(uint16(v)), 2
	case uint16:
		bits, sizeBytes = uint64(v), 2
	case int32:
		bits, sizeBytes = uint64(uint32(v)), 4
	case uint32:
		bits, sizeBytes = uint64(v), 4
	case int64:
		bits, sizeBytes = uint64(v), 8
	case uint64:
		bits, sizeBytes = v, 8
	case float32:
		bits, sizeBytes = uint64(math.Float32bits(v)), 4
	case float64:
		bits, sizeBytes = math.Float64bits(v), 8
	}
	out := make([]byte, sizeBytes)
	for index := range out {
		out[index] = byte(bits >> (8 * index))
	}
	return out
}
