package cx

// buildLlvmLinkerCode is the linker of a build, chosen by
// buildLlvmLinkerChoose from --llvm-linker and the tools found.
type buildLlvmLinkerCode int32

const (
	buildLlvmLinkerCodeClang buildLlvmLinkerCode = iota
	buildLlvmLinkerCodeTinygo
)
