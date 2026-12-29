package sandbox

import (
	"fmt"
)

// FileError is a class A failure of a file operation, nil on success. A
// refused program path has a FileErrorReason and no text until
// FileErrorTextOf builds it, so the run path builds no string (#412).
type FileError struct {
	FileErrorCode      FileErrorCode
	FileErrorOperation FileOperationCode
	FileErrorReason    FilePathReason
	FileErrorText      FileErrorReportText
	FileErrorPath      FileErrorPathText
}

// FileErrorTextOf returns the text of the failure of the path in pathText.
// VIOLATION STRHOT-358: B, the failure text for the file log and for callers that print it, #412.
func (fileError *FileError) FileErrorTextOf(pathText []byte) FileErrorReportText {
	switch fileError.FileErrorReason {
	case FilePathReasonNone:
		return fileError.FileErrorText
	case FilePathReasonTooLong:
		return FileErrorReportText(fmt.Sprintf("program path %q: longer than %d bytes", pathText, PathLengthMaximum))
	case FilePathReasonByteOutsidePrintableAscii:
		if index := pathByteOutsidePrintableAsciiIndexFind(pathText); index >= 0 {
			return FileErrorReportText(fmt.Sprintf("program path %q holds byte 0x%02x at offset %d, a path holds only printable ASCII, 0x%02x to 0x%02x", pathText, pathText[index], index, pathByteAsciiPrintableFirstCode, pathByteAsciiPrintableLastCode))
		}
	case FilePathReasonRootMissing:
		return "no sandbox root is open for this program"
	}
	return FileErrorReportText(fmt.Sprintf("program path %q: %s", pathText, filePathReasonText[fileError.FileErrorReason]))
}

// FileErrorWrap wraps a Go error of a file operation of another package,
// at its module boundary.
func FileErrorWrap(operation FileOperationCode, path string, fileSystemError error) *FileError {
	return fileErrorFromFileSystemError(operation, []byte(path), fileSystemError)
}
