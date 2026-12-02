//go:build !js

package sandbox

// fileSystemLocalStorageOpen refuses the local storage backing, which only a
// js/wasm build has.
func fileSystemLocalStorageOpen() (FileSystem, *FileError) {
	return nil, &FileError{FileErrorCode: FileErrorCodeSandboxRootMissing, FileErrorOperation: FileOperationSandboxRootOpen, FileErrorMessage: "the localstorage file system needs a js/wasm build of cx"}
}
