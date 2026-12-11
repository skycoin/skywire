package hostcommand

import (
	"encoding/binary"
)

// CommandIntegerCount is the number of integer slots of a command and of a
// result.
const CommandIntegerCount = 4

// commandIntegersAppend appends the count of integers up to the last
// nonzero one and those integers.
func commandIntegersAppend(buffer []byte, integers *[CommandIntegerCount]int64) []byte {
	count := CommandIntegerCount
	for count > 0 && integers[count-1] == 0 {
		count--
	}
	buffer = append(buffer, byte(count))
	for _, integer := range integers[:count] {
		buffer = binary.AppendVarint(buffer, integer)
	}
	return buffer
}

// commandIntegersDecode reads what commandIntegersAppend wrote.
func commandIntegersDecode(input []byte, integers *[CommandIntegerCount]int64) (int, RecordErrorCode) {
	if len(input) == 0 {
		return 0, RecordErrorCodeTruncated
	}
	count := int(input[0])
	if count > CommandIntegerCount {
		return 0, RecordErrorCodeIntegerCount
	}
	*integers = [CommandIntegerCount]int64{}
	position := 1
	for index := 0; index < count; index++ {
		integer, used, code := commandVarintDecode(input[position:])
		if code != RecordErrorCodeNone {
			return 0, code
		}
		integers[index] = integer
		position += used
	}
	if count > 0 && integers[count-1] == 0 {
		return 0, RecordErrorCodeIntegerCount
	}
	return position, RecordErrorCodeNone
}

// commandVarintDecode reads a zigzag varint with the checks of
// CommandUvarintDecode.
func commandVarintDecode(input []byte) (int64, int, RecordErrorCode) {
	zigzag, used, code := CommandUvarintDecode(input)
	if code != RecordErrorCodeNone {
		return 0, 0, code
	}
	return int64(zigzag>>1) ^ -int64(zigzag&1), used, RecordErrorCodeNone
}

// commandUvarintSize returns the bytes binary.AppendUvarint writes for
// unsignedInteger.
func commandUvarintSize(unsignedInteger uint64) int {
	uvarintBytes := 1
	for unsignedInteger >= 0x80 {
		unsignedInteger >>= 7
		uvarintBytes++
	}
	return uvarintBytes
}
