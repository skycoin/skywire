//go:build !js

package sandbox

// FileSystemBackingDefault is the backing a host gets when it names none,
// the OS file system on a native build.
const FileSystemBackingDefault = FileSystemBackingOs
