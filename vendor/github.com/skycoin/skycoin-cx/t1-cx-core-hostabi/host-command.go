package hostabi

import "encoding/binary"

// The header of a command struct. Flags are always 0.
const (
	CommandLengthOffset      = 0
	CommandTypeOffset        = 4
	CommandFlagsOffset       = 6
	CommandErrorOffset       = 8
	CommandHeaderSizeBytes   = 16
	CommandFieldSizeBytes    = 8
	commandAlignmentMinusOne = 7
)

// Command is one command struct where it lies in the ring. The host reads the
// inputs and writes the outputs there, so nothing is copied.
type Command []byte

// CommandTypeOf returns the type in the header.
func (command Command) CommandTypeOf() CommandType {
	return CommandType(binary.LittleEndian.Uint16(command[CommandTypeOffset:]))
}

// CommandErrorOf returns the error in the header, 0 for success.
func (command Command) CommandErrorOf() CommandError {
	return CommandError(command.CommandField(CommandErrorOffset))
}

// CommandErrorSet writes the error in the header.
func (command Command) CommandErrorSet(commandError CommandError) {
	command.CommandFieldSet(CommandErrorOffset, int64(commandError))
}

// CommandField returns the i64 at offset, one of the offsets of
// command-layout_gen.go.
func (command Command) CommandField(offset int) int64 {
	return int64(binary.LittleEndian.Uint64(command[offset:]))
}

// CommandFieldSet writes the i64 at offset.
func (command Command) CommandFieldSet(offset int, field int64) {
	binary.LittleEndian.PutUint64(command[offset:], uint64(field))
}
