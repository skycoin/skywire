package hostcommand

// CommandClassRecordName is the name of a command class in the record text.
type CommandClassRecordName string

// The class names of the record text, one for each class and one for a
// number that is not a class.
const (
	CommandClassRecordNamePure      CommandClassRecordName = "pure"
	CommandClassRecordNameHostState CommandClassRecordName = "host-state"
	CommandClassRecordNameExternal  CommandClassRecordName = "external"
	CommandClassRecordNameOutput    CommandClassRecordName = "output"
	CommandClassRecordNameInvalid   CommandClassRecordName = "invalid"
)
