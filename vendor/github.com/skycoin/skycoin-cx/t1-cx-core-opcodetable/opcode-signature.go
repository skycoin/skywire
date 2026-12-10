package opcodetable

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes" // thin: only Code; core types, keep
)

// OpcodeGroup is the package that holds the handler of an opcode. It decides
// the build tags the opcode is linked under, see OpcodeLinked.
type OpcodeGroup uint8

// Opcode groups. OpcodeGroupNone is a number without a definition row.
const (
	OpcodeGroupNone OpcodeGroup = iota
	// OpcodeGroupCore is t4-cx-runtime-opcodes and t4-cx-runtime-printer, and the rows
	// without a handler.
	OpcodeGroupCore
	// OpcodeGroupOsCore is t4-cx-library-osopcodes, left out by the nocxos tag.
	OpcodeGroupOsCore
	// OpcodeGroupRegexp is t4-cx-library-regexp, left out by the noregexp tag.
	OpcodeGroupRegexp
	// OpcodeGroupCxfx is t6-cx-library-graphics, linked only with the cxfx tag.
	OpcodeGroupCxfx
	// OpcodeGroupCipher is the cipher library in t4-cx-library-cipher, left out by the
	// nocipher tag.
	OpcodeGroupCipher
	// OpcodeGroupNet is the net library in t4-cx-library-netopcodes, in every build of cx and
	// in the cores built with cxcorelibrarynet.
	OpcodeGroupNet
	// OpcodeGroupFile is the file library in t5-cx-library-fileopcodes, left out by the nocxos
	// tag.
	OpcodeGroupFile
	// OpcodeGroupTerminal is the terminal library in t4-cx-library-terminalopcodes, in
	// every build and every core.
	OpcodeGroupTerminal
	// OpcodeGroupReflect is the reflect library in t4-cx-library-reflectopcodes, in
	// every build and every core (decision D150).
	OpcodeGroupReflect
	// OpcodeGroupSerialize is the serialize library in t4-cx-library-serializeopcodes, in
	// every build and every core (decision D150).
	OpcodeGroupSerialize
	// OpcodeGroupMeta is the meta library in t4-cx-library-metaopcodes, in every
	// build and every core (decision D151).
	OpcodeGroupMeta
	// OpcodeGroupCxir is the cxir library in t4-cx-library-cxiropcodes, in every
	// build and every core (decision D153).
	OpcodeGroupCxir
	// OpcodeGroupCompiler is the compiler library in t4-cx-library-compileropcodes,
	// in every build of cx and in no core, as it drives the Go compiler (decision D152).
	OpcodeGroupCompiler
	// OpcodeGroupOsproc is the osproc library, whose handlers share
	// t5-cx-library-fileopcodes with the file library and which the nocxos tag
	// leaves out (decisions D119 and D170).
	OpcodeGroupOsproc
	OpcodeGroupCount
)

// OpcodeParameterForm is the kind of an opcode parameter.
type OpcodeParameterForm uint8

// Opcode parameter forms.
const (
	OpcodeParameterFormNone OpcodeParameterForm = iota
	OpcodeParameterFormAtomic
	OpcodeParameterFormSlice
	OpcodeParameterFormStruct
)

// OpcodeParameter is one input or output of an opcode signature. Type is the
// atomic type or the element type of a slice. Struct is the row of
// OpcodeParameterStructTable of a struct parameter.
type OpcodeParameter struct {
	OpcodeParameterForm   OpcodeParameterForm
	OpcodeParameterType   valuetypes.Code
	OpcodeParameterStruct uint8
}

// CXStructName is the CX source name of a struct type, such as Regexp.
type CXStructName string

// CXParameterName is the CX source name of a function parameter.
type CXParameterName string

// OpcodeParameterStruct is a struct type an opcode takes or returns, with the
// name the parameter has.
type OpcodeParameterStruct struct {
	OpcodeParameterStructPackage syspackages.PackageName
	OpcodeParameterStructType    CXStructName
	OpcodeParameterStructName    CXParameterName
}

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

// NativeName is one row of NativeNameTable, the name a program calls a
// built-in by and its code, an opcode number or a LibraryFunctionKey.
type NativeName struct {
	NativeNameText CXBuiltinName
	NativeNameCode int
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
}

// OpcodeLibraryAssignment is one row of opcodeLibraryAssignmentTable, an opcode of
// a group that is not a library which is gated as a library.
type OpcodeLibraryAssignment struct {
	OpcodeLibraryAssignmentBuiltinName CXBuiltinName
	OpcodeLibraryAssignmentLibraryCode int
}

// opcodeLibraryAssignmentTable lists by hand the opcodes of the clock and random
// libraries, whose groups hold ungated opcodes too (#822).
var opcodeLibraryAssignmentTable = [...]OpcodeLibraryAssignment{
	{"time.Sleep", LibraryCodeClock}, {"time.UnixMilli", LibraryCodeClock}, {"time.UnixNano", LibraryCodeClock},
	{"i8.rand", LibraryCodeRandom}, {"i16.rand", LibraryCodeRandom}, {"i32.rand", LibraryCodeRandom}, {"i64.rand", LibraryCodeRandom},
	{"ui8.rand", LibraryCodeRandom}, {"ui16.rand", LibraryCodeRandom}, {"ui32.rand", LibraryCodeRandom}, {"ui64.rand", LibraryCodeRandom},
	{"f32.rand", LibraryCodeRandom}, {"f64.rand", LibraryCodeRandom},
}

// opcodeLibraryByCode is the library of each opcode of
// opcodeLibraryAssignmentTable by its number, built while the package
// initializes.
var opcodeLibraryByCode = opcodeLibraryByCodeMake()

func opcodeLibraryByCodeMake() [OpcodeSignatureTableSize]uint8 {
	var libraries [OpcodeSignatureTableSize]uint8
	for _, row := range opcodeLibraryAssignmentTable {
		if opcode, found := OpcodeLifecycleLiveByName(row.OpcodeLibraryAssignmentBuiltinName); found {
			libraries[opcode.Code] = uint8(row.OpcodeLibraryAssignmentLibraryCode)
		}
	}
	return libraries
}

// OpcodeLibraryOf returns the system library whose function opcode code is,
// 0 for an opcode of no library. A run calls it only when it enables the
// library, which the loader checks once before the run (decision D119).
func OpcodeLibraryOf(code int) int {
	if library := opcodeGroupLibrary[OpcodeSignatureOf(code).OpcodeSignatureGroup]; library != 0 {
		return library
	}
	if code > 0 && code < OpcodeSignatureTableSize {
		return int(opcodeLibraryByCode[code])
	}
	return 0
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
