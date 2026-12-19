package hostpath

// ShellScriptFile is the script cx shell reads when it is named as the
// first argument.
type ShellScriptFile struct {
	parts pathBaseRelative
}

// ShellScriptFileNew validates pathText as a host path that names a file.
func ShellScriptFileNew(pathText string) (ShellScriptFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return ShellScriptFile{}, refusal
	}
	return ShellScriptFile{parts: parts}, nil
}

// Text returns the path as given.
func (scriptFile ShellScriptFile) Text() string {
	return scriptFile.parts.text()
}
