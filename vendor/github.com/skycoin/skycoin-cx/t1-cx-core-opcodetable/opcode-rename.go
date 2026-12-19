package opcodetable

// OpcodeRename is one row of OpcodeRenameTable.
type OpcodeRename struct {
	Code           int
	BuiltinNameOld CXBuiltinName
	BuiltinNameNew CXBuiltinName
	Version        int64
}
