//go:build js

package sandbox

// FileSystemBackingDefault is the backing a host gets when it names none,
// the ram disk under js/wasm (decision D170). A js host that wants files to
// outlive the page implements FileSystem over its local storage and sets it
// as ast.CXProgram.ProgramFileSystem.
const FileSystemBackingDefault = FileSystemBackingMemory
