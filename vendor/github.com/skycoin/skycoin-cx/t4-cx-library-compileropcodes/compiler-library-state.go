// Package compileropcodes holds the compiler library, the opcodes of
// opcodetable.OpcodeGroupCompiler (decision D152). A CX program hands it
// source text, and it runs the Go compiler of cx on it: parse, check and
// lower. A lowered program is an image in the ir.ImageStore of sys/cxir, and
// the structs and functions of a parsed program are sys/reflect handles.
// The Go compiler is not linked here: cx gives the library a Compiler. The
// old loop runs the Op functions and vm runs VmOpcodeRun.
package compileropcodes

import (
	gidtag "github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-output"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// AstTag is the tag of an AST handle, see docs/GidVariants.md.
const AstTag uint8 = gidtag.CompilerAst

// The Gid layout of t1-cx-core-objmodel, bits 0 to 31 the index, 32 to 55
// the generation and 56 to 63 the tag.
const (
	astGidGenerationShift = 32
	astGidTagShift        = 56
	astGenerationMax      = 0xFFFFFF
)

// LibraryRoomDefault is the room of a program that calls the library, about
// 272 KiB.
var LibraryRoomDefault = LibraryRoom{
	LibraryRoomSourceFiles: 16,
	LibraryRoomSourceBytes: 256 << 10,
	LibraryRoomAsts:        4,
	LibraryRoomErrors:      64,
	LibraryRoomErrorBytes:  16 << 10,
}

// Library is the state of the compiler library.
var Library LibraryState

// The texts of the errors the library adds itself.
var (
	errorTextUnlinked   = []byte("error: this build of cx does not link the Go compiler, run the program with cx")
	errorTextNoSource   = []byte("error: no source files, append one with compiler.CxCompilerSourceFileAppend")
	errorTextStoreFull  = []byte("error: the image does not fit the image store")
	errorTextAstsFull   = []byte("error: every AST of the compiler library is in use, release one")
	errorTextAstInvalid = []byte("error: no such AST")
)

// LibraryPrepare makes the room of a run that enables operations and writes
// in output mode mode. table is the type table of reflect and store the
// images of the old loop, nil on vm, which passes its own to every call. It
// keeps LibraryCompiler.
func LibraryPrepare(operations *opcodetable.OpcodeSet, mode output.Mode, table []byte, store *ir.ImageStore) {
	room := LibraryRoomDefault
	Library = LibraryState{
		LibraryCompiler:      Library.LibraryCompiler,
		LibraryOperations:    *operations,
		LibraryOutputMode:    mode,
		LibraryTypeTable:     table,
		LibraryImageStore:    store,
		librarySourceNames:   make([][]byte, 0, room.LibraryRoomSourceFiles),
		librarySourceTexts:   make([][]byte, 0, room.LibraryRoomSourceFiles),
		librarySourceBytes:   make([]byte, room.LibraryRoomSourceBytes),
		libraryAsts:          make([]astSlot, room.LibraryRoomAsts),
		libraryErrorLines:    make([]int32, room.LibraryRoomErrors),
		libraryErrorTexts:    make([][]byte, room.LibraryRoomErrors),
		libraryErrorBytes:    make([]byte, room.LibraryRoomErrorBytes),
		libraryNamesScratch:  make([][]byte, room.LibraryRoomSourceFiles),
		librarySourceScratch: make([][]byte, room.LibraryRoomSourceFiles),
	}
	for i := range Library.libraryAsts {
		Library.libraryAsts[i].astGeneration = 1
	}
}

// LibraryCompilerSet gives the library the Go compiler, once at the start
// of cx.
func LibraryCompilerSet(compiler Compiler) {
	Library.LibraryCompiler = compiler
}

// astGidCompose returns the handle of AST slot index.
func astGidCompose(index int, generation uint32) int64 {
	return int64(uint64(AstTag)<<astGidTagShift | uint64(generation)<<astGidGenerationShift | uint64(uint32(index)))
}

// wordAt returns header word index of a type table.
func wordAt(table []byte, index int) int32 {
	if 4*index+4 > len(table) {
		return 0
	}
	return int32(uint32(table[4*index]) | uint32(table[4*index+1])<<8 | uint32(table[4*index+2])<<16 | uint32(table[4*index+3])<<24)
}
