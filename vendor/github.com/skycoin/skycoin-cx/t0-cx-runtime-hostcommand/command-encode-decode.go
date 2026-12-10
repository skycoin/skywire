package hostcommand

import (
	"encoding/binary"
	"math"
)

// CommandIntegerCount is the number of integer slots of a command and of a
// result.
const CommandIntegerCount = 4

// Command is one action a program asks of its host. It has one fixed shape
// for every kind, so an opcode fills a Command the program keeps and the vm
// allocates nothing.
type Command struct {
	CommandKind CommandKind
	// CommandResource is the library resource handle, 0 when none.
	CommandResource int64
	// CommandIntegers are flags, sizes, ports, timeouts or coordinates.
	CommandIntegers [CommandIntegerCount]int64
	// CommandBytes is a path, payload, script or host name.
	CommandBytes []byte
}

// CommandResult is what the provider answers.
type CommandResult struct {
	// CommandResultCode is 0 or the error code of the kind.
	CommandResultCode     int32
	CommandResultResource int64
	CommandResultIntegers [CommandIntegerCount]int64
	CommandResultBytes    []byte
}

// CommandAppend appends the encoding of command to buffer, docs/Sandbox.md
// section 2: the kind as little endian u16, the resource as little endian
// i64, the count of integers up to the last nonzero one as a uvarint, each
// integer as a zigzag varint, and the bytes with a uvarint length. It
// allocates nothing when buffer has room.
func CommandAppend(buffer []byte, command *Command) []byte {
	buffer = binary.LittleEndian.AppendUint16(buffer, uint16(command.CommandKind))
	buffer = binary.LittleEndian.AppendUint64(buffer, uint64(command.CommandResource))
	buffer = commandIntegersAppend(buffer, &command.CommandIntegers)
	return CommandBytesAppend(buffer, command.CommandBytes)
}

// CommandResultAppend appends the encoding of commandResult to buffer: the
// code as a zigzag varint, then the resource, the integers and the bytes as
// CommandAppend writes them.
func CommandResultAppend(buffer []byte, commandResult *CommandResult) []byte {
	buffer = binary.AppendVarint(buffer, int64(commandResult.CommandResultCode))
	buffer = binary.LittleEndian.AppendUint64(buffer, uint64(commandResult.CommandResultResource))
	buffer = commandIntegersAppend(buffer, &commandResult.CommandResultIntegers)
	return CommandBytesAppend(buffer, commandResult.CommandResultBytes)
}

// CommandDecode reads the command CommandAppend wrote at the start of
// input into command and returns the bytes it used. CommandBytes points
// into input. Only the one encoding CommandAppend writes is accepted.
func CommandDecode(input []byte, command *Command) (int, RecordErrorCode) {
	if len(input) < 10 {
		return 0, RecordErrorCodeTruncated
	}
	kind := CommandKind(binary.LittleEndian.Uint16(input))
	if _, found := CommandKindRowOf(kind); !found {
		return 0, RecordErrorCodeKindUnknown
	}
	command.CommandKind = kind
	command.CommandResource = int64(binary.LittleEndian.Uint64(input[2:]))
	position := 10
	used, code := commandIntegersDecode(input[position:], &command.CommandIntegers)
	if code != RecordErrorCodeNone {
		return 0, code
	}
	position += used
	command.CommandBytes, used, code = CommandBytesDecode(input[position:])
	if code != RecordErrorCodeNone {
		return 0, code
	}
	return position + used, RecordErrorCodeNone
}

// CommandResultDecode reads the result CommandResultAppend wrote at the
// start of input into commandResult and returns the bytes it used.
// CommandResultBytes points into input.
func CommandResultDecode(input []byte, commandResult *CommandResult) (int, RecordErrorCode) {
	resultCode, position, code := commandVarintDecode(input)
	if code != RecordErrorCodeNone {
		return 0, code
	}
	if resultCode < math.MinInt32 || resultCode > math.MaxInt32 {
		return 0, RecordErrorCodeResultCode
	}
	if len(input) < position+8 {
		return 0, RecordErrorCodeTruncated
	}
	commandResult.CommandResultCode = int32(resultCode)
	commandResult.CommandResultResource = int64(binary.LittleEndian.Uint64(input[position:]))
	position += 8
	used, code := commandIntegersDecode(input[position:], &commandResult.CommandResultIntegers)
	if code != RecordErrorCodeNone {
		return 0, code
	}
	position += used
	commandResult.CommandResultBytes, used, code = CommandBytesDecode(input[position:])
	if code != RecordErrorCodeNone {
		return 0, code
	}
	return position + used, RecordErrorCodeNone
}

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

// CommandBytesAppend appends the length of content as a uvarint and then
// content.
func CommandBytesAppend(buffer []byte, content []byte) []byte {
	buffer = binary.AppendUvarint(buffer, uint64(len(content)))
	return append(buffer, content...)
}

// CommandBytesDecode reads what CommandBytesAppend wrote. The content
// points into input and has no room past its end, so an append to it
// copies.
func CommandBytesDecode(input []byte) ([]byte, int, RecordErrorCode) {
	contentBytes, position, code := CommandUvarintDecode(input)
	if code != RecordErrorCodeNone {
		return nil, 0, code
	}
	if contentBytes > uint64(len(input)-position) {
		return nil, 0, RecordErrorCodeTruncated
	}
	end := position + int(contentBytes)
	if contentBytes == 0 {
		return nil, end, RecordErrorCodeNone
	}
	return input[position:end:end], end, RecordErrorCodeNone
}

// CommandUvarintDecode reads a uvarint and refuses one longer than its
// integer needs, so every integer has one encoding.
func CommandUvarintDecode(input []byte) (uint64, int, RecordErrorCode) {
	unsignedInteger, used := binary.Uvarint(input)
	if used == 0 {
		return 0, 0, RecordErrorCodeTruncated
	}
	if used < 0 || used != commandUvarintSize(unsignedInteger) {
		return 0, 0, RecordErrorCodeNotCanonical
	}
	return unsignedInteger, used, RecordErrorCodeNone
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
