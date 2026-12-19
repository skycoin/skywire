package sandbox

import (
	"errors"
	"io/fs"
)

// FileErrorCode is a file failure code, 1001 to 1499, see docs/ErrorHandling.md.
type FileErrorCode uint32

const (
	FileErrorCodeNotFound              FileErrorCode = 1001
	FileErrorCodePermissionDenied      FileErrorCode = 1002
	FileErrorCodePathInvalid           FileErrorCode = 1003
	FileErrorCodePathOutsideSandbox    FileErrorCode = 1004
	FileErrorCodeSandboxRootMissing    FileErrorCode = 1005
	FileErrorCodeFileSystemCallFailure FileErrorCode = 1006
	FileErrorCodeContentInvalid        FileErrorCode = 1007
	// FileErrorCodeResourceNotOpen is a file command on a resource that is not
	// open, FileErrorCodeCommandInvalid a file command with a field out of
	// range, and FileErrorCodeEndOfFile a read that reached the end first.
	FileErrorCodeResourceNotOpen FileErrorCode = 1008
	FileErrorCodeCommandInvalid  FileErrorCode = 1009
	FileErrorCodeEndOfFile       FileErrorCode = 1010
)

var filePathReasonText = [...]FileErrorReportText{
	FilePathReasonEmpty:                     "empty",
	FilePathReasonNul:                       "contains a NUL byte",
	FilePathReasonBackslash:                 "contains '\\', use '/'",
	FilePathReasonAbsolute:                  "absolute",
	FilePathReasonVolume:                    "has a volume name",
	FilePathReasonLeavesSandbox:             "leaves the sandbox",
	FilePathReasonSandboxRoot:               "is the sandbox root",
	FilePathReasonByteOutsidePrintableAscii: "holds a byte that is not printable ASCII",
}

// fileSystemPathEscapeText is the text of os.errPathEscapes, which os.Root
// returns for a path or symlink that leaves the root (go/src/os/file.go).
const fileSystemPathEscapeText = "path escapes from parent"

// fileErrorFromFileSystemError wraps a Go error from the os package.
// VIOLATION STRHOT-268: B, a failed os call, its class told by the text of an unexported os error, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func fileErrorFromFileSystemError(operation FileOperationCode, pathText []byte, fileSystemError error) *FileError {
	code := FileErrorCodeFileSystemCallFailure
	var pathError *fs.PathError
	switch {
	case errors.As(fileSystemError, &pathError) && pathError.Err.Error() == fileSystemPathEscapeText:
		code = FileErrorCodePathOutsideSandbox
	case errors.Is(fileSystemError, fs.ErrNotExist):
		code = FileErrorCodeNotFound
	case errors.Is(fileSystemError, fs.ErrPermission):
		code = FileErrorCodePermissionDenied
	}
	return &FileError{
		FileErrorCode:      code,
		FileErrorOperation: operation,
		FileErrorText:      FileErrorReportText(fileSystemError.Error()),
		FileErrorPath:      FileErrorPathText(pathText),
	}
}
