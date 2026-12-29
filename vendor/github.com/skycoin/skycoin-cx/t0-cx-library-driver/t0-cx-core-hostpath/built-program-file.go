package hostpath

// BuiltProgramFile is the file cx build writes, a program appended to a core,
// an image or an LLVM module or executable.
type BuiltProgramFile struct {
	parts pathBaseRelative
}

// BuiltProgramFileNew validates pathText as a host path that names a file.
func BuiltProgramFileNew(pathText string) (BuiltProgramFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return BuiltProgramFile{}, refusal
	}
	return BuiltProgramFile{parts: parts}, nil
}

// Text returns the path as given.
func (builtProgramFile BuiltProgramFile) Text() string {
	return builtProgramFile.parts.text()
}
