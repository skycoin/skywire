package opcodetable

// NativeName is one row of NativeNameTable, the name a program calls a
// built-in by and its code, an opcode number or a LibraryFunctionKey.
type NativeName struct {
	NativeNameText CXBuiltinName
	NativeNameCode int
}
