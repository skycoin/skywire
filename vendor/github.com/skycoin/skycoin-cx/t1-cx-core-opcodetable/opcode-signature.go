package opcodetable

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes" // thin: only Code; core types, keep
)

// OpcodeSignature is the signature of one opcode. Its inputs and then its
// outputs are the rows of OpcodeParameterTable from ParameterFirst on.
type OpcodeSignature struct {
	OpcodeSignatureGroup          OpcodeGroup
	OpcodeSignatureHandled        bool
	OpcodeSignatureParameterFirst uint16
	OpcodeSignatureInputCount     uint8
	OpcodeSignatureOutputCount    uint8
}

// OpcodeSignatureOf returns the signature of opcode number code, with
// OpcodeGroupNone when it has no definition row.
func OpcodeSignatureOf(code int) OpcodeSignature {
	if code <= 0 || code >= len(OpcodeSignatureTable) {
		return OpcodeSignature{}
	}
	return OpcodeSignatureTable[code]
}

// OpcodeSignatureInputs returns the input parameters of signature. The caller
// must not change them.
func (signature OpcodeSignature) OpcodeSignatureInputs() []OpcodeParameter {
	first := int(signature.OpcodeSignatureParameterFirst)
	return OpcodeParameterTable[first : first+int(signature.OpcodeSignatureInputCount)]
}

// OpcodeSignatureOutputs returns the output parameters of signature. The
// caller must not change them.
func (signature OpcodeSignature) OpcodeSignatureOutputs() []OpcodeParameter {
	first := int(signature.OpcodeSignatureParameterFirst) + int(signature.OpcodeSignatureInputCount)
	return OpcodeParameterTable[first : first+int(signature.OpcodeSignatureOutputCount)]
}

// OpcodeOperatorOf returns the number of the typed form of the untyped
// operator for operands of type typeCode, 0 when there is none.
func OpcodeOperatorOf(typeCode valuetypes.Code, operator int) int {
	if typeCode >= valuetypes.COUNT || operator <= StartOfOperators || operator >= EndOfOperators {
		return 0
	}
	return int(OpcodeOperatorTable[typeCode][operator-StartOfOperators-1])
}

// OpcodeNameOf returns the name of the live opcode code, "" when none is.
func OpcodeNameOf(code int) CXBuiltinName {
	if code <= 0 || code >= len(OpcodeNameRowTable) || OpcodeNameRowTable[code] == 0 {
		return ""
	}
	return OpcodeLifecycleTable[OpcodeNameRowTable[code]-1].BuiltinName
}

// OpcodeNameBytesOf returns the bytes of OpcodeNameOf without building a
// string, nil when no name is. The caller must not write to them.
func OpcodeNameBytesOf(code int) []byte {
	if code <= 0 || code >= len(OpcodeNameRowTable) || OpcodeNameRowTable[code] == 0 {
		return nil
	}
	return opcodeLifecycleNames[OpcodeNameRowTable[code]-1]
}

// opcodeLifecycleNames holds the Name of each row of OpcodeLifecycleTable as
// bytes, built while the package initializes.
var opcodeLifecycleNames = opcodeLifecycleNamesMake()

func opcodeLifecycleNamesMake() [][]byte {
	names := make([][]byte, len(OpcodeLifecycleTable))
	for i := range OpcodeLifecycleTable {
		names[i] = []byte(OpcodeLifecycleTable[i].BuiltinName)
		names[i] = names[i][:len(names[i]):len(names[i])]
	}
	return names
}

// libraryFunctionKeyShift leaves room for 65535 functions per library.
const libraryFunctionKeyShift = 16

// LibraryFunctionKey returns the code of a library function in
// NativeNameTable. It is negative, so it never meets an opcode number.
func LibraryFunctionKey(library int, function int) int {
	return -(library<<libraryFunctionKeyShift | function)
}

// LibraryFunctionKeyParts returns the library and function numbers of key.
func LibraryFunctionKeyParts(key int) (library int, function int) {
	return -key >> libraryFunctionKeyShift, -key & (1<<libraryFunctionKeyShift - 1)
}

// opcodeGroupLinked says which groups this build links, by its build tags.
var opcodeGroupLinked = [OpcodeGroupCount]bool{
	OpcodeGroupCore:      true,
	OpcodeGroupOsCore:    opcodeGroupOsCoreLinked,
	OpcodeGroupRegexp:    opcodeGroupRegexpLinked,
	OpcodeGroupCxfx:      opcodeGroupCxfxLinked,
	OpcodeGroupCipher:    opcodeGroupCipherLinked,
	OpcodeGroupNet:       true,
	OpcodeGroupFile:      opcodeGroupFileLinked,
	OpcodeGroupTerminal:  true,
	OpcodeGroupReflect:   true,
	OpcodeGroupSerialize: true,
	OpcodeGroupMeta:      true,
	OpcodeGroupCxir:      true,
	OpcodeGroupCompiler:  true,
	OpcodeGroupOsproc:    opcodeGroupFileLinked,
	OpcodeGroupHostAbi:   true,
}

// opcodeGroupLibrary is the system library of each group whose opcodes are
// the functions of a library, 0 for the other groups.
var opcodeGroupLibrary = [OpcodeGroupCount]int{
	OpcodeGroupCipher:    LibraryCodeCipher,
	OpcodeGroupNet:       LibraryCodeNet,
	OpcodeGroupFile:      LibraryCodeFile,
	OpcodeGroupTerminal:  LibraryCodeTerminal,
	OpcodeGroupReflect:   LibraryCodeReflect,
	OpcodeGroupSerialize: LibraryCodeSerialize,
	OpcodeGroupMeta:      LibraryCodeMeta,
	OpcodeGroupCxir:      LibraryCodeCxir,
	OpcodeGroupCompiler:  LibraryCodeCompiler,
	OpcodeGroupOsproc:    LibraryCodeOsproc,
	OpcodeGroupCxfx:      LibraryCodeGraphics,
	OpcodeGroupHostAbi:   LibraryCodeHostAbi,
}

// opcodeLibraryAssignmentTable lists by hand the opcodes of the clock and random
// libraries, whose groups hold other opcodes too (#822). It goes before the group.
var opcodeLibraryAssignmentTable = [...]OpcodeLibraryAssignment{
	{"time.Sleep", LibraryCodeClock}, {"time.UnixMilli", LibraryCodeClock}, {"time.UnixNano", LibraryCodeClock},
	{"i8.rand", LibraryCodeRandom}, {"i16.rand", LibraryCodeRandom}, {"i32.rand", LibraryCodeRandom}, {"i64.rand", LibraryCodeRandom},
	{"ui8.rand", LibraryCodeRandom}, {"ui16.rand", LibraryCodeRandom}, {"ui32.rand", LibraryCodeRandom}, {"ui64.rand", LibraryCodeRandom},
	{"f32.rand", LibraryCodeRandom}, {"f64.rand", LibraryCodeRandom},
	{"cx-host-abi.clock-monotonic_nanoseconds-read", LibraryCodeClock}, {"cx-host-abi.clock-wall_nanoseconds-read", LibraryCodeClock},
	{"cx-host-abi.clock-monotonic_nanoseconds-wait", LibraryCodeClock},
	{"cx-host-abi.random_i64-generate", LibraryCodeRandom},
}

// opcodeLibraryByCode is the library of each opcode of
// opcodeLibraryAssignmentTable by its number, built while the package
// initializes.
var opcodeLibraryByCode = opcodeLibraryByCodeMake()

func opcodeLibraryByCodeMake() [OpcodeSignatureTableSize]uint8 {
	var libraries [OpcodeSignatureTableSize]uint8
	for _, row := range opcodeLibraryAssignmentTable {
		// A new opcode is above the generated size until generate-opcodes ran.
		if opcode, found := OpcodeLifecycleLiveByName(row.OpcodeLibraryAssignmentBuiltinName); found && opcode.Code < OpcodeSignatureTableSize {
			libraries[opcode.Code] = uint8(row.OpcodeLibraryAssignmentLibraryCode)
		}
	}
	return libraries
}

// OpcodeLibraryOf returns the system library whose function opcode code is,
// 0 for an opcode of no library. A run calls it only when it enables the
// library, which the loader checks once before the run (decision D119).
func OpcodeLibraryOf(code int) int {
	if code > 0 && code < OpcodeSignatureTableSize && opcodeLibraryByCode[code] != 0 {
		return int(opcodeLibraryByCode[code])
	}
	return opcodeGroupLibrary[OpcodeSignatureOf(code).OpcodeSignatureGroup]
}

// OpcodeLinked reports whether opcode code has a definition row and this
// build links its group, so the compiler knows its name.
func OpcodeLinked(code int) bool {
	return opcodeGroupLinked[OpcodeSignatureOf(code).OpcodeSignatureGroup]
}

// OpcodeHandled reports whether opcode code has a handler the opcode switch
// calls. The compiler replaces the opcodes without one.
func OpcodeHandled(code int) bool {
	return OpcodeSignatureOf(code).OpcodeSignatureHandled
}

// OpcodeOsprocOf reports whether opcode code is an opcode of the osproc
// library, whose handlers share their package with the file library.
func OpcodeOsprocOf(code int) bool {
	return code >= OpcodeOsprocRunOutputSplit && code <= OpcodeOsprocEnvironmentVariableRead
}
