package compileropcodes

// CompilerPackage is one package of a parsed program, its functions and
// structs as record numbers of CompilerParse.CompilerParseTypes, in name
// order, and its globals in declaration order.
type CompilerPackage struct {
	CompilerPackageName      []byte
	CompilerPackageFunctions []int32
	CompilerPackageStructs   []int32
	CompilerPackageGlobals   [][]byte
}
