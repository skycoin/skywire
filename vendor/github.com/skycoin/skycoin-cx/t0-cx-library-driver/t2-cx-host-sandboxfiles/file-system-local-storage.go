//go:build !js

package sandboxfiles

import "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"

// fileSystemLocalStorageOpen refuses the local storage backing, which only a
// js/wasm build has.
func fileSystemLocalStorageOpen() (sandbox.FileSystem, *sandbox.FileError) {
	return nil, &sandbox.FileError{FileErrorCode: sandbox.FileErrorCodeSandboxRootMissing, FileErrorOperation: sandbox.FileOperationSandboxRootOpen, FileErrorText: sandbox.FileErrorReportText("the localstorage file system needs a js/wasm build of cx")}
}
