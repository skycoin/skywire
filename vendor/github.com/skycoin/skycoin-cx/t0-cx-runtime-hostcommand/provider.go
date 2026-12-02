package hostcommand

// Provider runs commands against one host, docs/Sandbox.md section 5. A
// host opcode fills a Command it keeps, hands it to the provider bound to
// the program and reads the result. A recorder wraps a provider and a replay
// provider answers from a record, and the opcode cannot tell them apart.
type Provider interface {
	// ProviderName names the provider for the record header, never a host
	// path.
	ProviderName() string
	// ProviderCommandClass returns the class a command of kind has on this
	// provider, which tells a recorder whether to keep its result or its
	// hash. A file kind is host state on the OS backing and pure on the
	// ram disk.
	ProviderCommandClass(kind CommandKind) CommandClass
	// ProviderCommandRun runs command and sets every field of result.
	// CommandResultBytes may point into the provider and stays valid only
	// until the next command.
	ProviderCommandRun(command *Command, result *CommandResult)
}

// The modes of CommandKindFileOpen, its CommandIntegers[0]. They are fixed
// numbers because the os.O_* flags differ between hosts.
const (
	// CommandFileOpenModeRead opens an existing file for reading.
	CommandFileOpenModeRead int64 = 1
	// CommandFileOpenModeCreate opens for reading and writing, creating the
	// file or emptying it.
	CommandFileOpenModeCreate int64 = 2
	// CommandFileOpenModeReadWrite opens for reading and writing, creating
	// the file or keeping its content.
	CommandFileOpenModeReadWrite int64 = 3
)

// CommandFileOpenMake opens the program path for the mode. The result
// resource is the file handle.
func CommandFileOpenMake(path []byte, mode int64) Command {
	return Command{CommandKind: CommandKindFileOpen, CommandIntegers: [CommandIntegerCount]int64{mode}, CommandBytes: path}
}

// CommandFileCloseMake closes the file handle resource.
func CommandFileCloseMake(resource int64) Command {
	return Command{CommandKind: CommandKindFileClose, CommandResource: resource}
}

// CommandFileReadMake reads exactly count bytes from the file handle resource
// into the result bytes. Fewer bytes fail, with the bytes read kept.
func CommandFileReadMake(resource int64, count int64) Command {
	return Command{CommandKind: CommandKindFileRead, CommandResource: resource, CommandIntegers: [CommandIntegerCount]int64{count}}
}

// CommandFileReadWholeMake reads the whole file at the program path into
// the result bytes, without a file handle.
func CommandFileReadWholeMake(path []byte) Command {
	return Command{CommandKind: CommandKindFileRead, CommandBytes: path}
}

// CommandFileWriteMake writes content to the file handle resource. The result
// integer 0 is the count written.
func CommandFileWriteMake(resource int64, content []byte) Command {
	return Command{CommandKind: CommandKindFileWrite, CommandResource: resource, CommandBytes: content}
}

// CommandFileSeekMake moves the file handle resource to offset from whence, the
// io.Seek* number. The result integer 0 is the new offset.
func CommandFileSeekMake(resource int64, offset int64, whence int64) Command {
	return Command{CommandKind: CommandKindFileSeek, CommandResource: resource, CommandIntegers: [CommandIntegerCount]int64{offset, whence}}
}

// CommandFileSyncMake commits the writes of the file handle resource.
func CommandFileSyncMake(resource int64) Command {
	return Command{CommandKind: CommandKindFileSync, CommandResource: resource}
}

// CommandFileRemoveMake removes the file or empty directory at the program
// path.
func CommandFileRemoveMake(path []byte) Command {
	return Command{CommandKind: CommandKindFileRemove, CommandBytes: path}
}

// CommandDirectoryTreeCreateMake creates the directory at the program path
// and the missing directories above it.
func CommandDirectoryTreeCreateMake(path []byte) Command {
	return Command{CommandKind: CommandKindDirectoryTreeCreate, CommandBytes: path}
}

// CommandDirectoryTreeRemoveMake removes the program path and everything
// below it.
func CommandDirectoryTreeRemoveMake(path []byte) Command {
	return Command{CommandKind: CommandKindDirectoryTreeRemove, CommandBytes: path}
}

// CommandDirectoryEntriesReadMake lists the directory at the program path.
// The result bytes are the sorted names, one per line, a directory name
// ending in '/'.
func CommandDirectoryEntriesReadMake(path []byte) Command {
	return Command{CommandKind: CommandKindDirectoryEntriesRead, CommandBytes: path}
}

// CommandWorkingDirectoryReadMake reads the working directory of the
// backing into the result bytes, empty for the ram disk.
func CommandWorkingDirectoryReadMake() Command {
	return Command{CommandKind: CommandKindWorkingDirectoryRead}
}
