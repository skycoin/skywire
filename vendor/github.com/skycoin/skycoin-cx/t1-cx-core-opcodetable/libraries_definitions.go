package opcodetable

// LibraryFunctionDefinitionTable gives every live function of
// LibraryFunctionLifecycleTable its handler and signature, by library and
// then number. t2-cx-core-opcodegen reads it and writes the signature
// tables of libraries_signatures_gen.go and one switch per library, so the
// library functions are fixed when cx is compiled (decision D96). Only
// osproc.Run and cxshell.Run are left here, as the functions of the other
// libraries are opcodes (decision D119).
//
// GoFunction is the Go function the switch of the old loop calls,
// package.Function, with the package fileopcodes (t5-cx-library-fileopcodes,
// left out by the nocxos tag) for osproc and cxshellopcodes
// (t5-cx-library-cxshellopcodes) for cxshell. Inputs and Outputs are spelled as in
// OpcodeDefinitionTable. Read only.
var LibraryFunctionDefinitionTable = [...]LibraryFunctionDefinition{
	// library, number, name, handler, inputs, outputs
	{LibraryNumberOsproc, 1, "osproc.Run", "fileopcodes.OpOsprocRun", "str i32 i32 str", "i32 i32 str"},
	{LibraryNumberCxshell, 1, "cxshell.Run", "cxshellopcodes.OpCxshellRun", "str", "i32 str str"},
}

// LibraryFunctionDefinition is one row of LibraryFunctionDefinitionTable.
type LibraryFunctionDefinition struct {
	LibraryNumber int
	Number        int
	BuiltinName   CXBuiltinName
	GoFunction    DefinitionGoFunctionText
	Inputs        DefinitionParameterTypesText
	Outputs       DefinitionParameterTypesText
}

// LibraryFunctionCallDefined reports whether library has a function called
// through OpLibraryCall, which runs only while the whole library is enabled.
func LibraryFunctionCallDefined(library int) bool {
	for _, row := range LibraryFunctionDefinitionTable {
		if row.LibraryNumber == library {
			return true
		}
	}
	return false
}
