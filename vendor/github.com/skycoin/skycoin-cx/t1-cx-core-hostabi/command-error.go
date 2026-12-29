package hostabi

// CommandError is the error field of a command. The numbers are fixed for
// life. A file command also gives the FileErrorCode numbers from 1001 on.
type CommandError int64

const (
	CommandErrorNone CommandError = 0
	// CommandErrorRingFull is a command larger than the free part of the ring.
	CommandErrorRingFull CommandError = 1
	// CommandErrorRange is a negative size or time, or a start and count outside the
	// buffer or the bytes passed.
	CommandErrorRange                 CommandError = 2
	CommandErrorStringInvalid         CommandError = 3
	CommandErrorStringTableFull       CommandError = 4
	CommandErrorBufferInvalid         CommandError = 5
	CommandErrorBufferTableFull       CommandError = 6
	CommandErrorBufferMemoryFull      CommandError = 7
	CommandErrorReferenceCountMaximum CommandError = 8
	// CommandErrorUnsupported is a command the host of the run does not answer.
	CommandErrorUnsupported   CommandError = 9
	CommandErrorFileInvalid   CommandError = 10
	CommandErrorFileTableFull CommandError = 11
	// CommandErrorFileAccess is a read of a file opened to write, or a write to
	// one opened to read.
	CommandErrorFileAccess CommandError = 12
)
