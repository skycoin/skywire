package ast

// CompileSource is one source file of an imported package. Its path is the
// one the compile errors print.
type CompileSource struct {
	CompileSourcePath CXSourceFilePathText
	CompileSourceText string
}
