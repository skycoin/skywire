package ast

// CompileTarget holds the facts of the build that a compile-time #if reads
// as cx.OS, cx.ARCH, cx.Executor and cx.HostIndependent, see LanguageGuide.md.
type CompileTarget struct {
	// CompileTargetOS and CompileTargetArch are runtime.GOOS and
	// runtime.GOARCH of the cx that compiles when they are empty.
	CompileTargetOS   CompileTargetOperatingSystemName
	CompileTargetArch CompileTargetArchitectureName
	// CompileTargetExecutor is auto, old, vm or llvm, and auto when empty.
	CompileTargetExecutor CompileTargetExecutorName
	// CompileTargetHostIndependent is set by a host that needs the same
	// program on every host: #if may not read cx.OS, cx.ARCH or cx.Executor,
	// and cx.LibraryEnabled is false for every library.
	CompileTargetHostIndependent bool
	// CompileTargetSourcesClosed is set by a host that gives every file of
	// the program, so an import never reads CXPATH.
	CompileTargetSourcesClosed bool
}
