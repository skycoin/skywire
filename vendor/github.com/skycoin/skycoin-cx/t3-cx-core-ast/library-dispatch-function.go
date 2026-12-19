package ast

// LibraryDispatchFunction runs function of one system library on its
// operands and reports false for a number the library does not define. The
// switches are generated from constants.LibraryFunctionDefinitionTable
// (decision D96).
type LibraryDispatchFunction func(prgrm *CXProgram, function int, inputs []CXValue, outputs []CXValue) bool
