package opcodetable

// OpcodeParameterForm is the kind of an opcode parameter.
type OpcodeParameterForm uint8

// Opcode parameter forms.
const (
	OpcodeParameterFormNone OpcodeParameterForm = iota
	OpcodeParameterFormAtomic
	OpcodeParameterFormSlice
	OpcodeParameterFormStruct
	// OpcodeParameterFormFunction is a function type, a parameter of a
	// registered function that a Go function calls back (skycoin-cx#895).
	OpcodeParameterFormFunction
)
