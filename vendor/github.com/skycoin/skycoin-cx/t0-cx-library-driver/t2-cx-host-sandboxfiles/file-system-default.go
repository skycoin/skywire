//go:build !js

package sandboxfiles

import "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"

// FileSystemBackingDefault is the backing a host gets when it names none,
// the OS file system on a native build.
const FileSystemBackingDefault = sandbox.FileSystemBackingOs
