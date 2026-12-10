package opcodetable

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
)

// System libraries, see docs/Conventions.md and "System libraries" in
// LanguageGuide.md.
//
// A system library is a group of built-in functions that reach the operating
// system, such as files or the network, or that link a Go module outside the
// standard library, such as cipher. A program calls one through the
// single opcode OpLibraryCall with a library number and a function number,
// not through a row of OpcodeLifecycleTable. A library runs only when it is
// enabled for the run, see LibraryPolicyEnabledWhenImported.
//
// Library numbers and the function numbers of each library follow the
// opcode rules. A number is fixed for life and stored in serialized programs.
// A new library or function takes the next number after the highest. A
// deleted function keeps its row as deprecated, gets no handler, and its
// number is never reused before the row's reassignable version, computed by
// LanguageVersionReassignable. Number 0 is never assigned.

// Library numbers. LibraryCount is one past the highest and sizes the per
// library tables.
const (
	LibraryCodeFile      = 1
	LibraryCodeNet       = 2
	LibraryCodeOsproc    = 3
	LibraryCodeCipher    = 4
	LibraryCodeTerminal  = 5
	LibraryCodeReflect   = 6
	LibraryCodeSerialize = 7
	LibraryCodeMeta      = 8
	LibraryCodeCxir      = 9
	LibraryCodeCompiler  = 10
	LibraryCodeCxshell   = 11
	LibraryCodeClock     = 12
	LibraryCodeRandom    = 13
	LibraryCodeGraphics  = 14
	LibraryCount         = 15
)

// LibraryPolicyEnabledWhenImported is the default policy for a library that
// is not named in --enable. false keeps it disabled, so a program calls it
// only when the run enables it, `cx --enable=file,net program.cx`. true
// enables every library the program calls. Decision D17 on skycoin-cx#492.
const LibraryPolicyEnabledWhenImported = false

// Library is one row of LibraryTable. LibraryEnabledDefault enables the
// library unless --disable names it, and LibraryLinkedEveryCore links it into
// every cx build core with no cxcorelibrary tag.
type Library struct {
	LibraryCode            int
	LibraryName            syspackages.PackageLibraryName
	LibraryVersionAdded    int64
	LibraryEnabledDefault  bool
	LibraryLinkedEveryCore bool
}

// LibraryTable is every system library, in number order. LibraryName is the
// name --enable and --disable take. Library 3 was process until 2611290003,
// when it became osproc (decision D170). clock, random and graphics gate
// opcodes that always ran before (#822), so their opcode numbers did not
// change and they carry the language version of that time. Read only.
// CX loads no external library. Each one is wrapped by hand and gated with
// --enable, and no --unsafe flag to load outside code is planned (#822).
var LibraryTable = [...]Library{
	{LibraryCodeFile, "file", 2611230001, false, false},
	{LibraryCodeNet, "net", 2611230001, false, false},
	{LibraryCodeOsproc, "osproc", 2611230001, false, false},
	{LibraryCodeCipher, "cipher", 2611240003, false, false},
	{LibraryCodeTerminal, "terminal", 2611270001, true, true},
	{LibraryCodeReflect, "reflect", 2611280001, false, true},
	{LibraryCodeSerialize, "serialize", 2611280002, false, true},
	{LibraryCodeMeta, "meta", 2611280003, false, true},
	{LibraryCodeCxir, "cxir", 2611280004, false, true},
	{LibraryCodeCompiler, "compiler", 2611280005, false, false},
	{LibraryCodeCxshell, "cxshell", 2612010002, false, false},
	{LibraryCodeClock, "clock", 2612020001, false, true},
	{LibraryCodeRandom, "random", 2612020001, false, true},
	{LibraryCodeGraphics, "graphics", 2612020001, false, false},
}

// LibraryByName returns the library named libraryName.
func LibraryByName(libraryName syspackages.PackageLibraryName) (Library, bool) {
	for _, library := range LibraryTable {
		if library.LibraryName == libraryName {
			return library, true
		}
	}
	return Library{}, false
}

// LibraryNameOf returns the name of library libraryCode, "" when there is none.
func LibraryNameOf(libraryCode int) syspackages.PackageLibraryName {
	for _, library := range LibraryTable {
		if library.LibraryCode == libraryCode {
			return library.LibraryName
		}
	}
	return ""
}

// LibraryFunctionLifecycle is one row of LibraryFunctionLifecycleTable.
type LibraryFunctionLifecycle struct {
	LibraryCode         int
	FunctionCode        int
	BuiltinName         CXBuiltinName
	VersionAdded        int64
	VersionDeprecated   int64
	VersionReassignable int64
}

// LibraryFunctionLifecycleTable is every function number ever assigned in a
// system library, by library and then number. The name is the CX name the
// program calls. The file, net and process functions were opcodes before
// 2611230001, and cipher.KeyPairGenerate was cipher.GenerateKeyPair before
// 2611240003, see the deprecated rows of OpcodeLifecycleTable. The blocking
// tcp functions 1 to 4 gave way to the batched net functions in 2611240004.
// osproc.Run was os.Run before 2611290003. Read only.
var LibraryFunctionLifecycleTable = [...]LibraryFunctionLifecycle{
	// library, number, name, version added, version deprecated, version reassignable
	{LibraryCodeFile, 1, "os.GetWorkingDirectory", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 2, "os.LogFile", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 3, "os.Open", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 4, "os.Create", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 5, "os.Close", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 6, "os.Seek", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 7, "os.ReadStr", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 8, "os.ReadF64", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 9, "os.ReadF32", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 10, "os.ReadUI64", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 11, "os.ReadUI32", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 12, "os.ReadUI16", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 13, "os.ReadUI8", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 14, "os.ReadI64", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 15, "os.ReadI32", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 16, "os.ReadI16", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 17, "os.ReadI8", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 18, "os.ReadBOOL", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 19, "os.ReadF64Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 20, "os.ReadF32Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 21, "os.ReadUI64Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 22, "os.ReadUI32Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 23, "os.ReadUI16Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 24, "os.ReadUI8Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 25, "os.ReadI64Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 26, "os.ReadI32Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 27, "os.ReadI16Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 28, "os.ReadI8Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 29, "os.ReadAllText", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 30, "os.WriteStr", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 31, "os.WriteF64", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 32, "os.WriteF32", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 33, "os.WriteUI64", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 34, "os.WriteUI32", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 35, "os.WriteUI16", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 36, "os.WriteUI8", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 37, "os.WriteI64", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 38, "os.WriteI32", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 39, "os.WriteI16", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 40, "os.WriteI8", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 41, "os.WriteBOOL", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 42, "os.WriteF64Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 43, "os.WriteF32Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 44, "os.WriteUI64Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 45, "os.WriteUI32Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 46, "os.WriteUI16Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 47, "os.WriteUI8Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 48, "os.WriteI64Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 49, "os.WriteI32Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 50, "os.WriteI16Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 51, "os.WriteI8Slice", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 52, "json.Open", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 53, "json.Close", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 54, "json.More", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 55, "json.Next", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 56, "json.Type", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 57, "json.Delim", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 58, "json.Bool", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 59, "json.Float64", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 60, "json.Int64", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 61, "json.Str", 2611230001, 2611240002, 2711240001},
	{LibraryCodeFile, 62, "StartCPUProfile", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 63, "StopCPUProfile", 2611230001, 2611250005, 2711250001},
	{LibraryCodeFile, 64, "os.OpenReadWrite", 2611250001, 2611250005, 2711250001},
	{LibraryCodeFile, 65, "os.Sync", 2611250001, 2611250005, 2711250001},
	{LibraryCodeFile, 66, "os.Remove", 2611250001, 2611250005, 2711250001},
	{LibraryCodeNet, 1, "tcp.Dial", 2611230001, 2611240004, 2711240001},
	{LibraryCodeNet, 2, "tcp.Listen", 2611230001, 2611240004, 2711240001},
	{LibraryCodeNet, 3, "tcp.Accept", 2611230001, 2611240004, 2711240001},
	{LibraryCodeNet, 4, "tcp.Close", 2611230001, 2611240004, 2711240001},
	{LibraryCodeNet, 5, "net.Update", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 6, "net.ReadyCount", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 7, "net.ReadyNext", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 8, "net.Clock", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 9, "net.Read", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 10, "net.Write", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 11, "net.Close", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 12, "net.TimeoutSet", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 13, "net.TCPListen", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 14, "net.TCPDial", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 15, "net.UDPListen", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 16, "net.UDPDial", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 17, "net.UDPReadFrom", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 18, "net.UDPWriteTo", 2611240004, 2611250004, 2711250001},
	{LibraryCodeNet, 19, "net.UDPPeerResolve", 2611240004, 2611250004, 2711250001},
	{LibraryCodeOsproc, 1, "osproc.Run", 2611230001, 0, 0},
	{LibraryCodeCipher, 1, "cipher.HashOfBytes", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCipher, 2, "cipher.HashStateNew", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCipher, 3, "cipher.HashStateWrite", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCipher, 4, "cipher.HashStateSum", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCipher, 5, "cipher.HashStateRelease", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCipher, 6, "cipher.SignatureVerify", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCipher, 7, "cipher.SignatureRecoverPubKey", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCipher, 8, "cipher.SignatureSign", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCipher, 9, "cipher.KeyPairGenerate", 2611240003, 2611250003, 2711250001},
	{LibraryCodeCxshell, 1, "cxshell.Run", 2612010002, 0, 0},
}

// LibraryFunctionLiveByName returns the live function named builtinName of
// library.
func LibraryFunctionLiveByName(library int, builtinName CXBuiltinName) (LibraryFunctionLifecycle, bool) {
	for _, row := range LibraryFunctionLifecycleTable {
		if row.LibraryCode == library && row.BuiltinName == builtinName && row.VersionDeprecated == 0 {
			return row, true
		}
	}
	return LibraryFunctionLifecycle{}, false
}

// LibraryFunctionLiveByCode returns the live function functionCode of library.
func LibraryFunctionLiveByCode(library int, functionCode int) (LibraryFunctionLifecycle, bool) {
	for _, row := range LibraryFunctionLifecycleTable {
		if row.LibraryCode == library && row.FunctionCode == functionCode && row.VersionDeprecated == 0 {
			return row, true
		}
	}
	return LibraryFunctionLifecycle{}, false
}

// LibraryFunctionLiveNameBytes returns the name of the live function functionCode
// of library without building a string, nil when there is none. The caller
// must not write to it.
func LibraryFunctionLiveNameBytes(library int, functionCode int) []byte {
	for i := range LibraryFunctionLifecycleTable {
		row := &LibraryFunctionLifecycleTable[i]
		if row.LibraryCode == library && row.FunctionCode == functionCode && row.VersionDeprecated == 0 {
			return libraryFunctionLifecycleNames[i]
		}
	}
	return nil
}

// libraryFunctionLifecycleNames holds the Name of each row of
// LibraryFunctionLifecycleTable as bytes, built while the package
// initializes.
var libraryFunctionLifecycleNames = libraryFunctionLifecycleNamesMake()

func libraryFunctionLifecycleNamesMake() [][]byte {
	names := make([][]byte, len(LibraryFunctionLifecycleTable))
	for i := range LibraryFunctionLifecycleTable {
		names[i] = []byte(LibraryFunctionLifecycleTable[i].BuiltinName)
		names[i] = names[i][:len(names[i]):len(names[i])]
	}
	return names
}

// LibraryLinkedEveryCoreOf reports whether every cx build core links library
// libraryCode, so no core is named after it.
func LibraryLinkedEveryCoreOf(libraryCode int) bool {
	return libraryCode > 0 && libraryCode < LibraryCount && LibraryTable[libraryCode-1].LibraryLinkedEveryCore
}
