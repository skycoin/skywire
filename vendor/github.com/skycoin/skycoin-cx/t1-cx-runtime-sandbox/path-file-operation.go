package sandbox

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"sort"
	"unsafe"

	"github.com/skycoin/skycoin-cx/t0-cx-library-filetable"
	filelog "github.com/skycoin/skycoin-cx/t0-cx-runtime-filelog"
)

// PathLengthMaximum is the longest path a program may pass, in bytes. Synth
// set "Path lengths max of 255 characters" on 2026-12-08, #414.
const PathLengthMaximum = 255

// A program path holds only printable ASCII, the bytes from space to tilde,
// as Synth set "Unicode banned in path names" on 2026-12-08, #414.
const (
	pathByteAsciiPrintableFirstCode = 0x20
	pathByteAsciiPrintableLastCode  = 0x7e
)

// Path is a path a running CX program passes to a file opcode, validated to
// stay inside the sandbox root, see #414 and #433. It views the cleaned bytes
// that PathClean appended, which the calling library keeps in its pool (D139).
type Path struct {
	pathText []byte
}

// Text returns the cleaned, slash separated path. The caller must not write
// to it.
func (programPath Path) Text() []byte {
	return programPath.pathText
}

// PathFromBytes validates a path read from program memory and returns it
// cleaned in new bytes.
func PathFromBytes(pathBytes []byte) (Path, *FileError) {
	return PathClean(nil, pathBytes)
}

// PathClean validates a path read from program memory and appends it cleaned
// to dst, returning a Path that views the appended bytes. It must be
// relative, use only '/' and not start with ".." once cleaned.
func PathClean(dst []byte, pathBytes []byte) (Path, *FileError) {
	switch {
	case len(pathBytes) == 0:
		return pathReject(FileErrorCodePathInvalid, FilePathReasonEmpty, pathBytes)
	case len(pathBytes) > PathLengthMaximum:
		return pathReject(FileErrorCodePathInvalid, FilePathReasonTooLong, pathBytes)
	case bytes.IndexByte(pathBytes, 0) >= 0:
		return pathReject(FileErrorCodePathInvalid, FilePathReasonNul, pathBytes)
	case pathByteOutsidePrintableAsciiIndexFind(pathBytes) >= 0:
		return pathReject(FileErrorCodePathInvalid, FilePathReasonByteOutsidePrintableAscii, pathBytes)
	case bytes.IndexByte(pathBytes, '\\') >= 0:
		return pathReject(FileErrorCodePathInvalid, FilePathReasonBackslash, pathBytes)
	case pathBytes[0] == '/':
		return pathReject(FileErrorCodePathOutsideSandbox, FilePathReasonAbsolute, pathBytes)
	case len(pathBytes) >= 2 && pathBytes[1] == ':' && pathDriveLetter(pathBytes[0]):
		return pathReject(FileErrorCodePathOutsideSandbox, FilePathReasonVolume, pathBytes)
	}
	start := len(dst)
	dst = pathCleanAppend(dst, pathBytes)
	cleaned := dst[start:len(dst):len(dst)]
	if len(cleaned) == 2 && cleaned[0] == '.' && cleaned[1] == '.' || len(cleaned) >= 3 && cleaned[0] == '.' && cleaned[1] == '.' && cleaned[2] == '/' {
		return pathReject(FileErrorCodePathOutsideSandbox, FilePathReasonLeavesSandbox, pathBytes)
	}
	return Path{pathText: cleaned}, nil
}

// pathCleanAppend appends the shortest path equal to the relative path in
// pathText, the result of path.Clean in go/src/path/path.go, without a Go string.
func pathCleanAppend(dst []byte, pathText []byte) []byte {
	start := len(dst)
	dotdot := start
	for r := 0; r < len(pathText); {
		switch {
		case pathText[r] == '/':
			r++
		case pathText[r] == '.' && (r+1 == len(pathText) || pathText[r+1] == '/'):
			r++
		case pathText[r] == '.' && pathText[r+1] == '.' && (r+2 == len(pathText) || pathText[r+2] == '/'):
			r += 2
			switch {
			case len(dst) > dotdot:
				w := len(dst) - 1
				for w > dotdot && dst[w] != '/' {
					w--
				}
				dst = dst[:w]
			default:
				if len(dst) > start {
					dst = append(dst, '/')
				}
				dst = append(dst, '.', '.')
				dotdot = len(dst)
			}
		default:
			if len(dst) > start {
				dst = append(dst, '/')
			}
			for ; r < len(pathText) && pathText[r] != '/'; r++ {
				dst = append(dst, pathText[r])
			}
		}
	}
	if len(dst) == start {
		dst = append(dst, '.')
	}
	return dst
}

func pathDriveLetter(letter byte) bool {
	return letter >= 'A' && letter <= 'Z' || letter >= 'a' && letter <= 'z'
}

func pathReject(code FileErrorCode, reason FilePathReason, pathBytes []byte) (Path, *FileError) {
	fileError := &FileError{
		FileErrorCode:      code,
		FileErrorOperation: FileOperationPathValidate,
		FileErrorReason:    reason,
	}
	if filelog.Enabled() {
		fileLogPrint(FileOperationPathValidate, nil, pathBytes, fileError)
	}
	return Path{}, fileError
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func rootCheck(fileSystem FileSystem, operation FileOperationCode) *FileError {
	if fileSystem != nil {
		return nil
	}
	return &FileError{
		FileErrorCode:      FileErrorCodeSandboxRootMissing,
		FileErrorOperation: operation,
		FileErrorReason:    FilePathReasonRootMissing,
	}
}

// FileOpen opens a program path for reading inside root.
// VIOLATION STRHOT-272: B, the path to os.Root.Open as a view of pool bytes, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func FileOpen(fileSystem FileSystem, programPath Path) (filetable.File, *FileError) {
	if fileError := rootCheck(fileSystem, FileOperationOpen); fileError != nil {
		return nil, fileError
	}
	if filelog.Enabled() {
		fileLogPrint(FileOperationOpen, fileSystem, programPath.pathText, nil)
	}
	file, err := fileSystem.FileSystemFileOpen(FileSystemPathText(unsafe.String(unsafe.SliceData(programPath.pathText), len(programPath.pathText))), os.O_RDONLY)
	if err != nil {
		return nil, pathFileError(FileOperationOpen, programPath, err)
	}
	return file, nil
}

// FileCreate creates or truncates a program path inside root.
// VIOLATION STRHOT-270: B, the path to os.Root.Create as a view of pool bytes, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func FileCreate(fileSystem FileSystem, programPath Path) (filetable.File, *FileError) {
	if fileError := rootCheck(fileSystem, FileOperationCreate); fileError != nil {
		return nil, fileError
	}
	if filelog.Enabled() {
		fileLogPrint(FileOperationCreate, fileSystem, programPath.pathText, nil)
	}
	file, err := fileSystem.FileSystemFileOpen(FileSystemPathText(unsafe.String(unsafe.SliceData(programPath.pathText), len(programPath.pathText))), os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return nil, pathFileError(FileOperationCreate, programPath, err)
	}
	return file, nil
}

// FileOpenReadWrite opens a program path inside root for
// reading and writing at any offset, creating it when it does not exist and
// keeping its content when it does.
// VIOLATION STRHOT-349: B, the path to os.Root.OpenFile as a view of pool bytes, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func FileOpenReadWrite(fileSystem FileSystem, programPath Path) (filetable.File, *FileError) {
	if fileError := rootCheck(fileSystem, FileOperationOpenReadWrite); fileError != nil {
		return nil, fileError
	}
	if filelog.Enabled() {
		fileLogPrint(FileOperationOpenReadWrite, fileSystem, programPath.pathText, nil)
	}
	file, err := fileSystem.FileSystemFileOpen(FileSystemPathText(unsafe.String(unsafe.SliceData(programPath.pathText), len(programPath.pathText))), os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, pathFileError(FileOperationOpenReadWrite, programPath, err)
	}
	return file, nil
}

// FileRemove removes a program path inside root, a file or an
// empty directory. A symlink is removed itself, never what it points to.
// VIOLATION STRHOT-350: B, the path to os.Root.Remove as a view of pool bytes, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func FileRemove(fileSystem FileSystem, programPath Path) *FileError {
	if fileError := rootCheck(fileSystem, FileOperationRemove); fileError != nil {
		return fileError
	}
	if filelog.Enabled() {
		fileLogPrint(FileOperationRemove, fileSystem, programPath.pathText, nil)
	}
	if err := fileSystem.FileSystemFileRemove(FileSystemPathText(unsafe.String(unsafe.SliceData(programPath.pathText), len(programPath.pathText)))); err != nil {
		return pathFileError(FileOperationRemove, programPath, err)
	}
	return nil
}

// DirectoryCreate creates the directory at a program path inside root and
// every missing directory above it. An existing directory is no failure.
// VIOLATION STRHOT-365: B, the path to os.Root.MkdirAll as a view of pool bytes, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func DirectoryCreate(fileSystem FileSystem, programPath Path) *FileError {
	if fileError := rootCheck(fileSystem, FileOperationDirectoryCreate); fileError != nil {
		return fileError
	}
	if filelog.Enabled() {
		fileLogPrint(FileOperationDirectoryCreate, fileSystem, programPath.pathText, nil)
	}
	if err := fileSystem.FileSystemDirectoryTreeCreate(FileSystemPathText(unsafe.String(unsafe.SliceData(programPath.pathText), len(programPath.pathText)))); err != nil {
		return pathFileError(FileOperationDirectoryCreate, programPath, err)
	}
	return nil
}

// DirectoryRemove removes the file or directory at a program path inside
// root and everything below it. It refuses the sandbox root itself.
// VIOLATION STRHOT-366: B, the path to os.Root.RemoveAll as a view of pool bytes, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func DirectoryRemove(fileSystem FileSystem, programPath Path) *FileError {
	if fileError := rootCheck(fileSystem, FileOperationDirectoryRemove); fileError != nil {
		return fileError
	}
	if len(programPath.pathText) == 1 && programPath.pathText[0] == '.' {
		fileError := &FileError{
			FileErrorCode:      FileErrorCodePathInvalid,
			FileErrorOperation: FileOperationDirectoryRemove,
			FileErrorReason:    FilePathReasonSandboxRoot,
		}
		if filelog.Enabled() {
			fileLogPrint(FileOperationDirectoryRemove, nil, programPath.pathText, fileError)
		}
		return fileError
	}
	if filelog.Enabled() {
		fileLogPrint(FileOperationDirectoryRemove, fileSystem, programPath.pathText, nil)
	}
	if err := fileSystem.FileSystemDirectoryTreeRemove(FileSystemPathText(unsafe.String(unsafe.SliceData(programPath.pathText), len(programPath.pathText)))); err != nil {
		return pathFileError(FileOperationDirectoryRemove, programPath, err)
	}
	return nil
}

// DirectoryList appends the names of the entries of the directory at a
// program path inside root to dst, sorted, one per line, each ending in a
// new line and a directory name in '/' before it.
// VIOLATION STRHOT-367: B, the path to os.Root.Open as a view of pool bytes, and the entry names Go gives as strings, sorted and copied out, #412.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func DirectoryList(dst []byte, fileSystem FileSystem, programPath Path) ([]byte, *FileError) {
	if fileError := rootCheck(fileSystem, FileOperationDirectoryList); fileError != nil {
		return dst, fileError
	}
	if filelog.Enabled() {
		fileLogPrint(FileOperationDirectoryList, fileSystem, programPath.pathText, nil)
	}
	entries, err := fileSystem.FileSystemDirectoryEntriesRead(FileSystemPathText(unsafe.String(unsafe.SliceData(programPath.pathText), len(programPath.pathText))))
	if err != nil {
		return dst, pathFileError(FileOperationDirectoryList, programPath, err)
	}
	sort.Slice(entries, func(left int, right int) bool {
		return entries[left].FileSystemEntryName < entries[right].FileSystemEntryName
	})
	for _, entry := range entries {
		dst = append(dst, entry.FileSystemEntryName...)
		if entry.FileSystemEntryDirectory {
			dst = append(dst, '/')
		}
		dst = append(dst, '\n')
	}
	return dst, nil
}

// FileRead reads a whole program path inside root.
func FileRead(fileSystem FileSystem, programPath Path) ([]byte, *FileError) {
	file, fileError := FileOpen(fileSystem, programPath)
	if fileError != nil {
		fileError.FileErrorOperation = FileOperationRead
		return nil, fileError
	}
	defer file.Close()
	content, err := io.ReadAll(file)
	if err != nil {
		return nil, pathFileError(FileOperationRead, programPath, err)
	}
	return content, nil
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func pathFileError(operation FileOperationCode, programPath Path, err error) *FileError {
	fileError := fileErrorFromFileSystemError(operation, programPath.pathText, err)
	if filelog.Enabled() {
		fileLogPrint(operation, nil, programPath.pathText, fileError)
	}
	return fileError
}

// fileLogPrint prints one line of the file log that os.LogFile turns on: the
// operation on pathText in root, or its failure when fileError is not nil.
// VIOLATION STRHOT-357: B, the file log text to stdout, only while os.LogFile has turned it on, #412.
func fileLogPrint(operation FileOperationCode, fileSystem FileSystem, pathText []byte, fileError *FileError) {
	switch {
	case fileError != nil && operation == FileOperationPathValidate:
		fmt.Printf("program path rejected: %s\n", fileError.FileErrorTextOf(pathText))
	case fileError != nil:
		fmt.Printf("program file operation %d failed: %s\n", operation, fileError.FileErrorTextOf(pathText))
	default:
		fmt.Printf("%s '%s' in '%s'\n", fileOperationName(operation), pathText, fileSystem.FileSystemName())
	}
}

// FileOperationLogText is what the file log prints for an operation.
type FileOperationLogText string

func fileOperationName(operation FileOperationCode) FileOperationLogText {
	switch operation {
	case FileOperationOpen:
		return "FileOpen: Opening"
	case FileOperationCreate:
		return "FileCreate: Creating"
	case FileOperationOpenReadWrite:
		return "FileOpenReadWrite: Opening"
	case FileOperationRemove:
		return "FileRemove: Removing"
	case FileOperationDirectoryCreate:
		return "DirectoryCreate: Creating"
	case FileOperationDirectoryRemove:
		return "DirectoryRemove: Removing"
	case FileOperationDirectoryList:
		return "DirectoryList: Listing"
	}
	return "file operation"
}

// PathMove returns programPath viewing text, which holds the same bytes, as
// when the caller has interned them in its pool. Other bytes give the empty
// Path, which no file operation accepts.
func PathMove(programPath Path, text []byte) Path {
	if !bytes.Equal(programPath.pathText, text) {
		return Path{}
	}
	return Path{pathText: text}
}

// pathByteOutsidePrintableAsciiIndexFind returns the offset of the first
// byte of pathBytes that is not printable ASCII, or -1.
func pathByteOutsidePrintableAsciiIndexFind(pathBytes []byte) int {
	for index := 0; index < len(pathBytes); index++ {
		if pathBytes[index] < pathByteAsciiPrintableFirstCode || pathBytes[index] > pathByteAsciiPrintableLastCode {
			return index
		}
	}
	return -1
}
