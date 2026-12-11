package compileropcodes

// CompilerError is one compile error, its line and the text cx prints for it
// without the newline.
type CompilerError struct {
	CompilerErrorLine int32
	CompilerErrorText []byte
}
