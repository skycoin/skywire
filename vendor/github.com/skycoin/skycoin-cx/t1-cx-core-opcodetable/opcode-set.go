package opcodetable

import "strings"

// OpcodeSetWordCount is the number of 64 bit words of an OpcodeSet.
const OpcodeSetWordCount = (OpcodeSignatureTableSize + 63) / 64

// OpcodeSet is a set of opcode numbers, one bit per number of the opcode
// table. It has a fixed size and allocates nothing.
type OpcodeSet [OpcodeSetWordCount]uint64

// OpcodeSetAdd adds opcode code to set.
func (set *OpcodeSet) OpcodeSetAdd(code int) {
	if code > 0 && code < OpcodeSignatureTableSize {
		set[code>>6] |= 1 << (uint(code) & 63)
	}
}

// OpcodeSetContains reports whether set holds opcode code.
func (set *OpcodeSet) OpcodeSetContains(code int) bool {
	return code > 0 && code < OpcodeSignatureTableSize && set[code>>6]&(1<<(uint(code)&63)) != 0
}

// OpcodeSetLibraryAdd adds every opcode of library to set.
func (set *OpcodeSet) OpcodeSetLibraryAdd(library int) {
	for _, row := range OpcodeDefinitionTable {
		if OpcodeLibraryOf(row.Code) == library {
			set.OpcodeSetAdd(row.Code)
		}
	}
}

// OpcodeSetLibraryAny reports whether set holds an opcode of library.
func (set *OpcodeSet) OpcodeSetLibraryAny(library int) bool {
	for _, row := range OpcodeDefinitionTable {
		if OpcodeLibraryOf(row.Code) == library && set.OpcodeSetContains(row.Code) {
			return true
		}
	}
	return false
}

// LibraryOperationEnableName is the name --enable takes for one library
// opcode, the library name, a dot and the CX function name after its
// package, such as cipher.HashStateNew or file.Open.
type LibraryOperationEnableName string

// LibraryOperationName returns the name --enable takes for the library
// opcode code, the library name and the CX function name after its
// package, cipher.HashStateNew for cipher.HashStateNew and file.Open for
// os.Open. The random and graphics libraries span several packages, so
// theirs keep the package, random.i32.rand and graphics.gl.Clear. It
// returns "" for an opcode of no library.
func LibraryOperationName(code int) LibraryOperationEnableName {
	library := OpcodeLibraryOf(code)
	if library == 0 {
		return ""
	}
	builtinName := string(OpcodeNameOf(code))
	if dot := strings.LastIndexByte(builtinName, '.'); dot >= 0 && library != LibraryCodeRandom && library != LibraryCodeGraphics {
		builtinName = builtinName[dot+1:]
	}
	return LibraryOperationEnableName(string(LibraryNameOf(library)) + "." + builtinName)
}

// LibraryOperationByName returns the library opcode whose
// LibraryOperationName is enableName.
func LibraryOperationByName(enableName LibraryOperationEnableName) (int, bool) {
	for _, row := range OpcodeDefinitionTable {
		if OpcodeLibraryOf(row.Code) != 0 && LibraryOperationName(row.Code) == enableName {
			return row.Code, true
		}
	}
	return 0, false
}

// OpcodeSetLibraryRemove removes every opcode of library from set.
func (set *OpcodeSet) OpcodeSetLibraryRemove(library int) {
	for _, row := range OpcodeDefinitionTable {
		if OpcodeLibraryOf(row.Code) == library {
			set[row.Code>>6] &^= 1 << (uint(row.Code) & 63)
		}
	}
}

// OpcodeSetRemove removes opcode code from set.
func (set *OpcodeSet) OpcodeSetRemove(code int) {
	if code > 0 && code < OpcodeSignatureTableSize {
		set[code>>6] &^= 1 << (uint(code) & 63)
	}
}
