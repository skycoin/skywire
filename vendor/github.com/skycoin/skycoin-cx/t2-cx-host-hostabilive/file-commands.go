package hostabilive

import (
	"io"
	"math"

	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-core-hostcommand"
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
)

// The offsets of the fields that several file commands share.
const (
	fileOpenPathOffset = hostabi.FileOpenReadPathStringGidOffset
	fileOpenFileOffset = hostabi.FileOpenReadFileGidOffset
	fileErrorEndOfFile = 1010
)

// fileCommandRun runs one host command of the library file on the provider of
// the program, the one os.Open uses, so the same sandbox applies.
func (host *LiveHost) fileCommandRun(command hostcommand.Command) hostabi.CommandError {
	if host.liveHostFileProviderOf == nil {
		return hostabi.CommandErrorUnsupported
	}
	host.liveHostFileCommand = command
	host.liveHostFileProviderOf().ProviderCommandRun(&host.liveHostFileCommand, &host.liveHostFileResult)
	return hostabi.CommandError(host.liveHostFileResult.CommandResultCode)
}

// fileOpen opens the path of command in mode. With existing true a missing file
// is an error, checked with a read only open since the read and write mode
// creates one.
func (host *LiveHost) fileOpen(command hostabi.Command, mode int64, access hostabi.FileAccess, existing bool) {
	command.CommandErrorSet(host.fileOpenError(command, mode, access, existing))
}

func (host *LiveHost) fileOpenError(command hostabi.Command, mode int64, access hostabi.FileAccess, existing bool) hostabi.CommandError {
	path, stored := host.liveHostStrings.StringTableText(command.CommandField(fileOpenPathOffset))
	if !stored {
		return hostabi.CommandErrorStringInvalid
	}
	if host.liveHostFiles.FileTableFull() {
		return hostabi.CommandErrorFileTableFull
	}
	if existing {
		if commandError := host.fileCommandRun(hostcommand.CommandFileOpenMake(path, hostcommand.CommandFileOpenModeRead)); commandError != hostabi.CommandErrorNone {
			return commandError
		}
		if commandError := host.fileCommandRun(hostcommand.CommandFileCloseMake(host.liveHostFileResult.CommandResultResource)); commandError != hostabi.CommandErrorNone {
			return commandError
		}
	}
	if commandError := host.fileCommandRun(hostcommand.CommandFileOpenMake(path, mode)); commandError != hostabi.CommandErrorNone {
		return commandError
	}
	gid, commandError := host.liveHostFiles.FileTableAdd(host.liveHostFileResult.CommandResultResource, access)
	command.CommandFieldSet(fileOpenFileOffset, gid)
	return commandError
}

func (host *LiveHost) fileClose(command hostabi.Command) {
	gid := command.CommandField(hostabi.FileCloseFileGidOffset)
	resource, _, open := host.liveHostFiles.FileTableOpen(gid)
	if !open {
		command.CommandErrorSet(hostabi.CommandErrorFileInvalid)
		return
	}
	host.liveHostFiles.FileTableRemove(gid)
	command.CommandErrorSet(host.fileCommandRun(hostcommand.CommandFileCloseMake(resource)))
}

// fileBytesRead reads into the buffer in place. The end of the file before count
// bytes gives a smaller done_count and no error.
func (host *LiveHost) fileBytesRead(command hostabi.Command, bufferMemory []byte) {
	resource, access, content, commandError := host.fileBytes(command, bufferMemory)
	if commandError == hostabi.CommandErrorNone && access != hostabi.FileAccessRead {
		commandError = hostabi.CommandErrorFileAccess
	}
	if commandError == hostabi.CommandErrorNone {
		commandError = host.fileCommandRun(hostcommand.CommandFileSeekMake(resource, command.CommandField(hostabi.FileBytesReadFilePositionOffset), io.SeekStart))
	}
	if commandError == hostabi.CommandErrorNone {
		read := hostcommand.CommandFileReadMake(resource, int64(len(content)))
		read.CommandTarget = content
		commandError = host.fileCommandRun(read)
		command.CommandFieldSet(hostabi.FileBytesReadByteCountReadOffset, host.liveHostFileResult.CommandResultIntegers[0])
	}
	if commandError == fileErrorEndOfFile {
		commandError = hostabi.CommandErrorNone
	}
	command.CommandErrorSet(commandError)
}

// fileBytesWrite writes the bytes of the buffer in place. A file opened to append
// takes them at its end, with an offset of 0.
func (host *LiveHost) fileBytesWrite(command hostabi.Command, bufferMemory []byte) {
	resource, access, content, commandError := host.fileBytes(command, bufferMemory)
	offset, whence := command.CommandField(hostabi.FileBytesWriteFilePositionOffset), int64(io.SeekStart)
	switch {
	case commandError != hostabi.CommandErrorNone:
	case access == hostabi.FileAccessRead:
		commandError = hostabi.CommandErrorFileAccess
	case access == hostabi.FileAccessAppend && offset != 0:
		commandError = hostabi.CommandErrorRange
	case access == hostabi.FileAccessAppend:
		whence = io.SeekEnd
	}
	if commandError == hostabi.CommandErrorNone {
		commandError = host.fileCommandRun(hostcommand.CommandFileSeekMake(resource, offset, whence))
	}
	if commandError == hostabi.CommandErrorNone {
		commandError = host.fileCommandRun(hostcommand.CommandFileWriteMake(resource, content))
		command.CommandFieldSet(hostabi.FileBytesWriteByteCountWrittenOffset, host.liveHostFileResult.CommandResultIntegers[0])
	}
	command.CommandErrorSet(commandError)
}

// fileBytes checks the inputs of file_bytes_read and file_bytes_write, which have the same
// layout, and returns the part of the buffer they name.
func (host *LiveHost) fileBytes(command hostabi.Command, bufferMemory []byte) (int64, hostabi.FileAccess, []byte, hostabi.CommandError) {
	resource, access, open := host.liveHostFiles.FileTableOpen(command.CommandField(hostabi.FileBytesReadFileGidOffset))
	if !open {
		return 0, 0, nil, hostabi.CommandErrorFileInvalid
	}
	content, commandError := host.liveHostBuffers.BufferTableRange(command.CommandField(hostabi.FileBytesReadBufferGidOffset), command.CommandField(hostabi.FileBytesReadBufferPositionOffset), command.CommandField(hostabi.FileBytesReadByteCountOffset), bufferMemory)
	if commandError != hostabi.CommandErrorNone {
		return 0, 0, nil, commandError
	}
	if offset := command.CommandField(hostabi.FileBytesReadFilePositionOffset); offset < 0 || offset > math.MaxInt64-int64(len(content)) {
		return 0, 0, nil, hostabi.CommandErrorRange
	}
	return resource, access, content, hostabi.CommandErrorNone
}

func (host *LiveHost) fileSizeRead(command hostabi.Command) {
	resource, _, open := host.liveHostFiles.FileTableOpen(command.CommandField(hostabi.FileSizeReadFileGidOffset))
	if !open {
		command.CommandErrorSet(hostabi.CommandErrorFileInvalid)
		return
	}
	commandError := host.fileCommandRun(hostcommand.CommandFileSeekMake(resource, 0, io.SeekEnd))
	if commandError == hostabi.CommandErrorNone {
		command.CommandFieldSet(hostabi.FileSizeReadFileByteCountOffset, host.liveHostFileResult.CommandResultIntegers[0])
	}
	command.CommandErrorSet(commandError)
}

func (host *LiveHost) fileRemove(command hostabi.Command) {
	path, stored := host.liveHostStrings.StringTableText(command.CommandField(hostabi.FileRemovePathStringGidOffset))
	if !stored {
		command.CommandErrorSet(hostabi.CommandErrorStringInvalid)
		return
	}
	command.CommandErrorSet(host.fileCommandRun(hostcommand.CommandFileRemoveMake(path)))
}
