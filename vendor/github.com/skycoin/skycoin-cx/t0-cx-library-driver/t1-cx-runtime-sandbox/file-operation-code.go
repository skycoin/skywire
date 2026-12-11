package sandbox

// FileOperationCode is a file operation code, 1500 to 1999, see docs/ErrorHandling.md.
type FileOperationCode uint32

const (
	FileOperationOpen            FileOperationCode = 1501
	FileOperationCreate          FileOperationCode = 1502
	FileOperationRead            FileOperationCode = 1503
	FileOperationPathValidate    FileOperationCode = 1504
	FileOperationSandboxRootOpen FileOperationCode = 1505
	FileOperationWrite           FileOperationCode = 1506
	FileOperationOpenReadWrite   FileOperationCode = 1507
	FileOperationRemove          FileOperationCode = 1508
	FileOperationDirectoryCreate FileOperationCode = 1509
	FileOperationDirectoryRemove FileOperationCode = 1510
	FileOperationDirectoryList   FileOperationCode = 1511
)
