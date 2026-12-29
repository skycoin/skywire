package hostabi

// CommandDefinition describes one command. Every field is an i64 after the
// header, first the inputs, then the outputs, in the order listed here.
type CommandDefinition struct {
	CommandDefinitionType    CommandType
	CommandDefinitionName    CommandName
	CommandDefinitionInputs  []CommandFieldName
	CommandDefinitionOutputs []CommandFieldName
	CommandDefinitionBytes   CommandBytesDirection
}
