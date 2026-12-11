package sandbox

// FilePathReason says why a program path was refused, with the text
// FileErrorTextOf gives it, 0 for a failure the os package reported.
type FilePathReason uint32

const (
	FilePathReasonNone FilePathReason = iota
	FilePathReasonEmpty
	FilePathReasonTooLong
	FilePathReasonNul
	FilePathReasonBackslash
	FilePathReasonAbsolute
	FilePathReasonVolume
	FilePathReasonLeavesSandbox
	FilePathReasonRootMissing
	FilePathReasonSandboxRoot
	FilePathReasonByteOutsidePrintableAscii
)
