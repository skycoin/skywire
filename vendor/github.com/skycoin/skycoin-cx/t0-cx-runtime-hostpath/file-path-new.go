package hostpath

// DatabaseFile is the bolt file of the package store tools. The zero value
// is no file.
type DatabaseFile struct {
	parts pathBaseRelative
}

// DatabaseFileNew validates pathText as a host path that names a file.
func DatabaseFileNew(pathText string) (DatabaseFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return DatabaseFile{}, refusal
	}
	return DatabaseFile{parts: parts}, nil
}

// Text returns the path as given.
func (databaseFile DatabaseFile) Text() string {
	return databaseFile.parts.text()
}

// ProfileFile is a CPU or heap profile that cx writes.
type ProfileFile struct {
	parts pathBaseRelative
}

// ProfileFileNew validates pathText as a host path that names a file.
func ProfileFileNew(pathText string) (ProfileFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return ProfileFile{}, refusal
	}
	return ProfileFile{parts: parts}, nil
}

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

// Path returns the profile as a host path, for the file log.
func (profileFile ProfileFile) Path() Path {
	return Path(profileFile)
}

// NetReplayRecordFile is the replay record of the net library that a run
// writes with --net-record or reads with --net-replay or CX_NET_REPLAY.
type NetReplayRecordFile struct {
	parts pathBaseRelative
}

// NetReplayRecordFileNew validates pathText as a host path that names a file.
func NetReplayRecordFileNew(pathText string) (NetReplayRecordFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return NetReplayRecordFile{}, refusal
	}
	return NetReplayRecordFile{parts: parts}, nil
}

// Text returns the path as given.
func (recordFile NetReplayRecordFile) Text() string {
	return recordFile.parts.text()
}

// HostTraceFile is the file cx --trace appends the host commands of a run
// to, in the text form of t1-cx-runtime-hosttrace.
type HostTraceFile struct {
	parts pathBaseRelative
}

// HostTraceFileNew validates pathText as a host path that names a file.
func HostTraceFileNew(pathText string) (HostTraceFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return HostTraceFile{}, refusal
	}
	return HostTraceFile{parts: parts}, nil
}

// Text returns the path as given, or "" for the zero value, no trace.
func (traceFile HostTraceFile) Text() string {
	return traceFile.parts.text()
}

// ChainFile is a file cx chain reads or writes: the spec, a state, the
// calls, the log, the secret key or the output of -o.
type ChainFile struct {
	parts pathBaseRelative
}

// ChainFileNew validates pathText as a host path that names a file.
func ChainFileNew(pathText string) (ChainFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return ChainFile{}, refusal
	}
	return ChainFile{parts: parts}, nil
}

// Text returns the path as given, or "" for the zero value, a flag not given.
func (chainFile ChainFile) Text() string {
	return chainFile.parts.text()
}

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
