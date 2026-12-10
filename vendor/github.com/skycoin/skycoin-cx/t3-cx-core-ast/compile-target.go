package ast

// CompileTargetOperatingSystemName is a GOOS as cx.OS reads it, such as
// linux.
type CompileTargetOperatingSystemName string

// CompileTargetArchitectureName is a GOARCH as cx.ARCH reads it, such as
// amd64.
type CompileTargetArchitectureName string

// CompileTargetExecutorName is the executor as cx.Executor reads it, auto,
// old, vm or llvm.
type CompileTargetExecutorName string

// CompileTarget holds the facts of the build that a compile-time #if reads
// as cx.OS, cx.ARCH, cx.Executor and cx.ChainMode, see LanguageGuide.md.
type CompileTarget struct {
	// CompileTargetOS and CompileTargetArch are runtime.GOOS and
	// runtime.GOARCH of the cx that compiles when they are empty.
	CompileTargetOS   CompileTargetOperatingSystemName
	CompileTargetArch CompileTargetArchitectureName
	// CompileTargetExecutor is auto, old, vm or llvm, and auto when empty.
	CompileTargetExecutor CompileTargetExecutorName
	// CompileTargetChain is set when cx chain compiles the program.
	CompileTargetChain bool
}
