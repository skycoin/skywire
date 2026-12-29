package hostabi

// CommandBytesDirection says whether bytes follow the fields of a command.
type CommandBytesDirection uint8

const (
	// CommandBytesNone is a command of fixed size.
	CommandBytesNone CommandBytesDirection = iota
	// CommandBytesInput bytes go from the program to the host.
	CommandBytesInput
	// CommandBytesOutput bytes go from the host to the program.
	CommandBytesOutput
)
