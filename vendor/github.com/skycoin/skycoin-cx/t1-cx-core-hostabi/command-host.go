package hostabi

// CommandHost answers the commands of one program. It is the only boundary
// between a program and what runs its commands, so a live host, a host in
// memory and a replay are all a CommandHost.
type CommandHost interface {
	// CommandHostRun reads the inputs of command and writes its outputs and
	// error. bufferMemory is the memory of all buffers. False ends the program.
	CommandHostRun(command Command, bufferMemory []byte) bool
}
