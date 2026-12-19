package opcodetable

// OpcodeLibraryAssignment is one row of opcodeLibraryAssignmentTable, an opcode of
// a group that is not a library which is gated as a library.
type OpcodeLibraryAssignment struct {
	OpcodeLibraryAssignmentBuiltinName CXBuiltinName
	OpcodeLibraryAssignmentLibraryCode int
}
