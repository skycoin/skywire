package hostcommand

// CommandClass says how a command's result is recorded, docs/Sandbox.md
// section 4. The numbers are stored in records.
type CommandClass uint8

const (
	// CommandClassPure is a result that follows from earlier commands of
	// the run. The record holds only its hash.
	CommandClassPure CommandClass = 1
	// CommandClassHostState is a result that follows from host state at the
	// start of the run. The record holds the result.
	CommandClassHostState CommandClass = 2
	// CommandClassExternal is a result that comes from outside the run. The
	// record holds the result.
	CommandClassExternal CommandClass = 3
	// CommandClassOutput has no result the program reads. The record holds
	// only its hash.
	CommandClassOutput CommandClass = 4
)

// CommandClassName returns the name of class that the record text uses.
func CommandClassName(class CommandClass) CommandClassRecordName {
	switch class {
	case CommandClassPure:
		return CommandClassRecordNamePure
	case CommandClassHostState:
		return CommandClassRecordNameHostState
	case CommandClassExternal:
		return CommandClassRecordNameExternal
	case CommandClassOutput:
		return CommandClassRecordNameOutput
	}
	return CommandClassRecordNameInvalid
}
