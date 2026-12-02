// Package fileprovider runs the file commands of hostcommand on a
// sandbox.FileSystem, the host and memory providers of docs/Sandbox.md
// section 5 for the file kinds. Open files are kept by index in
// filetable, which the old loop and the vm share.
package fileprovider

import (
	"errors"
	"io"
	"math"
	"unsafe"

	"github.com/skycoin/skycoin-cx/t0-cx-library-filetable"
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
	sandbox "github.com/skycoin/skycoin-cx/t1-cx-runtime-sandbox"
)

// fileSystemProviderReadKeep is the largest read buffer the provider keeps
// for the next read. A larger read gets a buffer of its own.
const fileSystemProviderReadKeep = 1 << 16

// FileSystemProvider runs the file kinds on FileSystemProviderFileSystem,
// any backing: os, memory or localstorage. A nil file system fails every
// path command with FileErrorCodeSandboxRootMissing, as the file opcodes
// did before commands. The zero value is ready to use.
type FileSystemProvider struct {
	FileSystemProviderFileSystem sandbox.FileSystem
	// fileSystemProviderPath holds the path PathClean checks again, sized
	// once for the longest path so it never grows.
	fileSystemProviderPath []byte
	fileSystemProviderRead []byte
	fileSystemProviderList []byte
}

// FileSystemProviderMake returns a provider over fileSystem.
func FileSystemProviderMake(fileSystem sandbox.FileSystem) *FileSystemProvider {
	return &FileSystemProvider{FileSystemProviderFileSystem: fileSystem}
}

// ProviderName is "host" for the OS backing, "none" without a backing, and
// the backing name otherwise, "memory" or "localstorage".
func (provider *FileSystemProvider) ProviderName() string {
	switch fileSystem := provider.FileSystemProviderFileSystem.(type) {
	case nil:
		return "none"
	case *sandbox.FileSystemOs:
		return "host"
	default:
		return fileSystem.FileSystemName()
	}
}

// ProviderCommandClass returns pure for the file kinds on the ram disk and
// without a backing, whose results follow from the run, and the class of
// CommandKindTable, host state for the file kinds, otherwise.
func (provider *FileSystemProvider) ProviderCommandClass(kind hostcommand.CommandKind) hostcommand.CommandClass {
	row, found := hostcommand.CommandKindRowOf(kind)
	if !found {
		return hostcommand.CommandClassExternal
	}
	if row.CommandKindRowGroup == "file" {
		switch provider.FileSystemProviderFileSystem.(type) {
		case nil, *sandbox.FileSystemMemory:
			return hostcommand.CommandClassPure
		}
	}
	return row.CommandKindRowClass
}

// ProviderCommandRun runs one file command. A kind outside the file group
// fails with FileErrorCodeCommandInvalid.
func (provider *FileSystemProvider) ProviderCommandRun(command *hostcommand.Command, result *hostcommand.CommandResult) {
	*result = hostcommand.CommandResult{}
	switch command.CommandKind {
	case hostcommand.CommandKindFileOpen:
		provider.fileOpen(command, result)
	case hostcommand.CommandKindFileClose:
		index, file := fileSystemProviderFileOf(command.CommandResource)
		switch {
		case file == nil:
			fileSystemProviderFail(result, sandbox.FileErrorCodeResourceNotOpen)
		case !filetable.FileHandleClose(index):
			fileSystemProviderFail(result, sandbox.FileErrorCodeFileSystemCallFailure)
		}
	case hostcommand.CommandKindFileRead:
		if len(command.CommandBytes) > 0 {
			provider.fileReadWhole(command, result)
			return
		}
		provider.fileRead(command, result)
	case hostcommand.CommandKindFileWrite:
		_, file := fileSystemProviderFileOf(command.CommandResource)
		if file == nil {
			fileSystemProviderFail(result, sandbox.FileErrorCodeResourceNotOpen)
			return
		}
		written, err := file.Write(command.CommandBytes)
		result.CommandResultIntegers[0] = int64(written)
		if err != nil {
			fileSystemProviderFail(result, sandbox.FileErrorCodeFileSystemCallFailure)
		}
	case hostcommand.CommandKindFileSeek:
		_, file := fileSystemProviderFileOf(command.CommandResource)
		if file == nil {
			fileSystemProviderFail(result, sandbox.FileErrorCodeResourceNotOpen)
			return
		}
		position, err := file.Seek(command.CommandIntegers[0], int(command.CommandIntegers[1]))
		if err != nil {
			fileSystemProviderFail(result, sandbox.FileErrorCodeFileSystemCallFailure)
			return
		}
		result.CommandResultIntegers[0] = position
	case hostcommand.CommandKindFileSync:
		_, file := fileSystemProviderFileOf(command.CommandResource)
		switch {
		case file == nil:
			fileSystemProviderFail(result, sandbox.FileErrorCodeResourceNotOpen)
		case file.Sync() != nil:
			fileSystemProviderFail(result, sandbox.FileErrorCodeFileSystemCallFailure)
		}
	case hostcommand.CommandKindFileRemove, hostcommand.CommandKindDirectoryTreeCreate, hostcommand.CommandKindDirectoryTreeRemove, hostcommand.CommandKindDirectoryEntriesRead:
		provider.pathCommand(command, result)
	case hostcommand.CommandKindWorkingDirectoryRead:
		result.CommandResultBytes = provider.fileSystemProviderWorkingDirectoryRead()
	default:
		fileSystemProviderFail(result, sandbox.FileErrorCodeCommandInvalid)
	}
}

// fileSystemProviderWorkingDirectoryRead returns the working directory of
// the backing, nil without one.
// VIOLATION STRHOT-376: B, the backing gives the directory only as a Go string, viewed for the copy into program memory, #412.
func (provider *FileSystemProvider) fileSystemProviderWorkingDirectoryRead() []byte {
	if provider.FileSystemProviderFileSystem == nil {
		return nil
	}
	directory := provider.FileSystemProviderFileSystem.FileSystemWorkingDirectoryRead()
	return unsafe.Slice(unsafe.StringData(directory), len(directory))
}

// path checks the program path of command again with sandbox.PathClean, so
// a provider never trusts the bytes it is given, see docs/Sandbox.md
// section 8. A refused path sets the failure in result.
func (provider *FileSystemProvider) path(command *hostcommand.Command, result *hostcommand.CommandResult) (sandbox.Path, bool) {
	if provider.fileSystemProviderPath == nil {
		provider.fileSystemProviderPath = make([]byte, 0, sandbox.PathLengthMaximum)
	}
	programPath, fileError := sandbox.PathClean(provider.fileSystemProviderPath[:0], command.CommandBytes)
	if fileError != nil {
		fileSystemProviderFail(result, fileError.FileErrorCode)
		return sandbox.Path{}, false
	}
	return programPath, true
}

func (provider *FileSystemProvider) fileOpen(command *hostcommand.Command, result *hostcommand.CommandResult) {
	programPath, valid := provider.path(command, result)
	if !valid {
		return
	}
	fileSystem := provider.FileSystemProviderFileSystem
	var file filetable.File
	var fileError *sandbox.FileError
	switch command.CommandIntegers[0] {
	case hostcommand.CommandFileOpenModeRead:
		file, fileError = sandbox.FileOpen(fileSystem, programPath)
	case hostcommand.CommandFileOpenModeCreate:
		file, fileError = sandbox.FileCreate(fileSystem, programPath)
	case hostcommand.CommandFileOpenModeReadWrite:
		file, fileError = sandbox.FileOpenReadWrite(fileSystem, programPath)
	default:
		fileSystemProviderFail(result, sandbox.FileErrorCodeCommandInvalid)
		return
	}
	if fileError != nil {
		fileSystemProviderFail(result, fileError.FileErrorCode)
		return
	}
	result.CommandResultResource = int64(filetable.FileHandleTake(file))
}

func (provider *FileSystemProvider) fileReadWhole(command *hostcommand.Command, result *hostcommand.CommandResult) {
	programPath, valid := provider.path(command, result)
	if !valid {
		return
	}
	content, fileError := sandbox.FileRead(provider.FileSystemProviderFileSystem, programPath)
	if fileError != nil {
		fileSystemProviderFail(result, fileError.FileErrorCode)
		return
	}
	result.CommandResultBytes = content
}

// fileRead reads exactly the count of command, as binary.Read did before
// commands: io.ReadFull, so a short read fails.
func (provider *FileSystemProvider) fileRead(command *hostcommand.Command, result *hostcommand.CommandResult) {
	_, file := fileSystemProviderFileOf(command.CommandResource)
	if file == nil {
		fileSystemProviderFail(result, sandbox.FileErrorCodeResourceNotOpen)
		return
	}
	count := command.CommandIntegers[0]
	if uint64(count) > math.MaxInt {
		fileSystemProviderFail(result, sandbox.FileErrorCodeCommandInvalid)
		return
	}
	buffer := provider.fileSystemProviderRead
	switch {
	case count > fileSystemProviderReadKeep:
		buffer = make([]byte, count)
	case int64(cap(buffer)) < count:
		buffer = make([]byte, fileSystemProviderReadKeep)
		provider.fileSystemProviderRead = buffer
	}
	read, err := io.ReadFull(file, buffer[:count])
	result.CommandResultIntegers[0] = int64(read)
	result.CommandResultBytes = buffer[:read]
	switch {
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		fileSystemProviderFail(result, sandbox.FileErrorCodeEndOfFile)
	case err != nil:
		fileSystemProviderFail(result, sandbox.FileErrorCodeFileSystemCallFailure)
	}
}

// pathCommand runs the commands that name a path and return no file handle.
func (provider *FileSystemProvider) pathCommand(command *hostcommand.Command, result *hostcommand.CommandResult) {
	programPath, valid := provider.path(command, result)
	if !valid {
		return
	}
	fileSystem := provider.FileSystemProviderFileSystem
	var fileError *sandbox.FileError
	switch command.CommandKind {
	case hostcommand.CommandKindFileRemove:
		fileError = sandbox.FileRemove(fileSystem, programPath)
	case hostcommand.CommandKindDirectoryTreeCreate:
		fileError = sandbox.DirectoryCreate(fileSystem, programPath)
	case hostcommand.CommandKindDirectoryTreeRemove:
		fileError = sandbox.DirectoryRemove(fileSystem, programPath)
	case hostcommand.CommandKindDirectoryEntriesRead:
		var text []byte
		text, fileError = sandbox.DirectoryList(provider.fileSystemProviderList[:0], fileSystem, programPath)
		provider.fileSystemProviderList = text
		if fileError == nil {
			result.CommandResultBytes = text
		}
	}
	if fileError != nil {
		fileSystemProviderFail(result, fileError.FileErrorCode)
	}
}

// fileSystemProviderFileOf returns the file table index in resource and
// its open file, nil for one that is not open or outside int32.
func fileSystemProviderFileOf(resource int64) (int32, filetable.File) {
	if resource < math.MinInt32 || resource > math.MaxInt32 {
		return -1, nil
	}
	index := int32(resource)
	return index, filetable.FileHandleOf(index)
}

func fileSystemProviderFail(result *hostcommand.CommandResult, code sandbox.FileErrorCode) {
	result.CommandResultCode = int32(code)
}
