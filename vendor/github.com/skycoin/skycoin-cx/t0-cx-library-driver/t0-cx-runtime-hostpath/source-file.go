package hostpath

// SourceFile is a CX source file that cx or a tool reads from the host, as
// the command line names it or a directory listing finds it.
type SourceFile struct {
	parts pathBaseRelative
}

// SourceFileNew validates pathText as a host path that names a file.
func SourceFileNew(pathText string) (SourceFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return SourceFile{}, refusal
	}
	return SourceFile{parts: parts}, nil
}

// Text returns the path as given.
func (sourceFile SourceFile) Text() string {
	return sourceFile.parts.text()
}

// SourceFileInDirectoryNew validates pathText, a file found below the source
// directory directoryText that the command line named. That directory is the
// project folder, so an absolute one outside every project base becomes a
// project base and the whole part of pathText below it is checked. An empty
// directoryText, for a file named on the command line, is SourceFileNew.
func SourceFileInDirectoryNew(directoryText string, pathText string) (SourceFile, error) {
	if directoryText == "" {
		return SourceFileNew(pathText)
	}
	if _, refusal := pathDirectorySplit(directoryText, BaseKindProject); refusal != nil {
		return SourceFile{}, refusal
	}
	return SourceFileNew(pathText)
}
