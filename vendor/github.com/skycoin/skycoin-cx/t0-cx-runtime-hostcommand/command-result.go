package hostcommand

import (
	"encoding/binary"
	"math"
)

// CommandResult is what the provider answers.
type CommandResult struct {
	// CommandResultCode is 0 or the error code of the kind.
	CommandResultCode     int32
	CommandResultResource int64
	CommandResultIntegers [CommandIntegerCount]int64
	CommandResultBytes    []byte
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
