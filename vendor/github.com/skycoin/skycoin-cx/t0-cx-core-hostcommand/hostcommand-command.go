package hostcommand

import (
	"encoding/binary"
)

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
	// CommandTarget, when it holds the count of a CommandKindFileRead, takes the
	// bytes in place of a buffer of the provider. It is not encoded.
	CommandTarget []byte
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
