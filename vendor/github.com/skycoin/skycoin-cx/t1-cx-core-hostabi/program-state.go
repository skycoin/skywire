package hostabi

import "encoding/binary"

// BufferMemorySizeBytes is the size of cx_host_abi.buffer_memory, the global
// that holds the bytes of every buffer of a program.
const BufferMemorySizeBytes = 1 << 20

// CommandFixedSizeMaxBytes is the size of the largest command of fixed size.
const CommandFixedSizeMaxBytes = 64

// ProgramState is the host ABI of one program run: its command structs and its
// host. Both loops run commands through it, one at a time.
type ProgramState struct {
	// programStateCommand holds a command of fixed size. It is the first field, so
	// it starts at a multiple of 8.
	programStateCommand [CommandFixedSizeMaxBytes]byte
	// programStateRing holds the commands with bytes.
	programStateRing Ring
	programStateHost CommandHost
	// programStateWaitHost is programStateHost when it can wait, else nil.
	programStateWaitHost CommandWaitHost
	// ProgramStateBufferMemoryStart is the address of buffer_memory in the
	// memory of the program.
	ProgramStateBufferMemoryStart uint32
}

// ProgramStateMake returns the state of a run that host answers.
func ProgramStateMake(host CommandHost, bufferMemoryStart uint32) *ProgramState {
	waitHost, _ := host.(CommandWaitHost)
	return &ProgramState{programStateRing: RingMake(RingSizeBytes), programStateHost: host, programStateWaitHost: waitHost, ProgramStateBufferMemoryStart: bufferMemoryStart}
}

// ProgramStateCommandTake returns a struct with its header and cleared outputs,
// with room for bytesCount bytes after the fields, false when the ring has no
// room. The caller writes every input, as the struct may hold older ones.
func (state *ProgramState) ProgramStateCommandTake(commandType CommandType, bytesCount int) (Command, bool) {
	index := commandType.CommandTypeIndex()
	sizeBytes := CommandSizeTable[index]
	if commandType.CommandTypeVariable() {
		if bytesCount < 0 || bytesCount > RingSizeBytes {
			return nil, false
		}
		return state.programStateRing.RingTake(commandType, sizeBytes+bytesCount)
	}
	command := Command(state.programStateCommand[:sizeBytes:sizeBytes])
	binary.LittleEndian.PutUint64(command[CommandLengthOffset:], uint64(sizeBytes)|uint64(commandType)<<(8*CommandTypeOffset))
	command.CommandErrorSet(CommandErrorNone)
	for offset := CommandHeaderSizeBytes + CommandFieldSizeBytes*CommandInputCountTable[index]; offset < sizeBytes; offset += CommandFieldSizeBytes {
		command.CommandFieldSet(offset, 0)
	}
	return command, true
}

// ProgramStateCommandRun runs command, the last one taken. memory is the memory
// of the program. False ends the program.
func (state *ProgramState) ProgramStateCommandRun(command Command, memory []byte) bool {
	var bufferMemory []byte
	if start := uint64(state.ProgramStateBufferMemoryStart); start != 0 && start+BufferMemorySizeBytes <= uint64(len(memory)) {
		bufferMemory = memory[start : start+BufferMemorySizeBytes : start+BufferMemorySizeBytes]
	}
	if !command.CommandTypeOf().CommandTypeVariable() {
		return state.programStateHost.CommandHostRun(command, bufferMemory)
	}
	for {
		command, found := state.programStateRing.RingNext()
		if !found {
			return true
		}
		if !state.programStateHost.CommandHostRun(command, bufferMemory) {
			return false
		}
	}
}

// ProgramStateCommandsReclaim frees the ring after the program read the outputs.
func (state *ProgramState) ProgramStateCommandsReclaim() {
	state.programStateRing.RingReclaim()
}
