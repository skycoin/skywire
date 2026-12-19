package opcodetable

// OpcodeParameterForm is the kind of an opcode parameter.
type OpcodeParameterForm uint8

// Opcode parameter forms.
const (
	OpcodeParameterFormNone OpcodeParameterForm = iota
	OpcodeParameterFormAtomic
	OpcodeParameterFormSlice
	OpcodeParameterFormStruct
)
