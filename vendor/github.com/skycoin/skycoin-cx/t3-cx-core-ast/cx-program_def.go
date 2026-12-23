package ast

import (
	"bufio"
	"io"
	"math/rand/v2"
	"sync/atomic"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-runtime-hostpath"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-runtime-sandbox"
	"github.com/skycoin/skycoin-cx/t0-cx-library-terminal"
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-output"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	hosttrace "github.com/skycoin/skycoin-cx/t1-cx-runtime-hosttrace"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	fileprovider "github.com/skycoin/skycoin-cx/t2-cx-runtime-fileprovider"
)

// CXProgram is used to represent a full CX program.
//
// It is the root data structure for the declarations of all functions,
// variables and data structures.
type CXProgram struct {
	// Metadata
	//Remove Path //moved to cx/globals
	//Path string // Path to the CX project in the filesystem

	Stack StackSegmentStruct
	Data  DataSegmentStruct
	Heap  HeapSegmentStruct

	// Contents
	Packages map[stringpool.StringGid]CXPackageIndex // Packages in a CX program

	// Runtime information
	ProgramInput []CXArgumentIndex // OS input arguments
	//ProgramOutput []*CXArgument // outputs to the OS
	Memory []byte // Used when running the program

	// OBJMODEL: []CXCallGid or CXCallGid, phase 5 #367.
	// Now objects held by value, site S0186.
	// VIOLATION VMSIZE-029: a slice, sized once before the run, #418.
	CallStack     []CXCall           // Collection of function calls. Call stack is not in CX Memory.
	CallStackTop  valuetypes.Pointer // What function call is the currently being executed in the CallStack
	ProgramHalted bool               // Utility field for the runtime. Indicates if a CX program has already finished or not.
	Version       int64              // Language version, opcodetable.LanguageVersionCurrent when built.

	// ProgramLibrariesUsed marks, by library number, the system libraries the
	// program calls. ProgramLibrariesEnabled marks the ones this run may call,
	// set from --enable, see constants.LibraryPolicyEnabledWhenImported.
	ProgramLibrariesUsed    [opcodetable.LibraryCount]bool
	ProgramLibrariesEnabled [opcodetable.LibraryCount]bool
	// ProgramOperationsEnabled holds the library opcodes this run may call,
	// those --enable names one by one and, once loaded, every opcode of an
	// enabled library (decision D119).
	ProgramOperationsEnabled opcodetable.OpcodeSet
	// ProgramOutputMode is how the prints of a vm run reach the terminal, set
	// from --output-mode and stored in a built program (decision D142).
	ProgramOutputMode output.Mode

	// RuntimeError is the runtime error that ended the old loop, printed by
	// the printer package once the loop has returned.
	RuntimeError RuntimeErrorRecord

	// CompileErrorPrint prints the compile errors in CxIrState that are not
	// printed yet. The printer package sets it, see #413.
	CompileErrorPrint func(prgrm *CXProgram)

	// ProgramFileSystem is the backing every file opcode reaches its files
	// through, set by the host before the run, see sandbox.FileSystem and
	// #433. Nil means file opcodes fail.
	ProgramFileSystem sandbox.FileSystem

	// ProgramHostProvider runs the host commands of the run, set by the host
	// before the run, such as a recorder, see docs/Sandbox.md. Nil runs the
	// file commands on ProgramFileSystem, see ProgramHostProviderOf.
	ProgramHostProvider hostcommand.Provider
	// ProgramOsprocRun runs osproc.Run for vm, set by the osproc library when it
	// links, see fileopcodes.OsprocProgramCommandRun. Nil in a build without it.
	ProgramOsprocRun OsprocCommandRunFunction
	// ProgramOsprocCommandRun answers the osproc.Run calls of both loops in
	// place of a started process, set by a host that embeds the run. Nil
	// starts a process. The trace of the run records what it returns.
	ProgramOsprocCommandRun OsprocCommandRunFunction

	// ProgramStdoutWriter and ProgramStderrWriter take the output of the run,
	// set by a host that embeds it. Nil writes to the os.Stdout and os.Stderr
	// of the moment, see ProgramStdoutWriterOf and ProgramStderrWriterOf.
	ProgramStdoutWriter io.Writer
	ProgramStderrWriter io.Writer

	// ProgramExitHaltEnabled makes os.Exit end the program and not the
	// process, set by a host that embeds the run. os.Exit on the old loop then
	// sets ProgramExitCalled and ProgramExitCode and halts the program.
	ProgramExitHaltEnabled bool
	ProgramExitCalled      bool
	ProgramExitCode        int32

	// ProgramStopRequested asks the run to stop, set from any goroutine by
	// ProgramStopRequest. The old loop reads it at every step and vm at every
	// backward jump. ProgramStopped records that the old loop stopped for it.
	ProgramStopRequested atomic.Bool
	ProgramStopped       bool

	// ProgramHeapSizeInitialBytes, ProgramHeapFreeRatioMinimum and
	// ProgramHeapFreeRatioMaximum size the heap of this run, so two programs in
	// one process keep their own. ProgramMake copies them from opcodetable.
	ProgramHeapSizeInitialBytes valuetypes.Pointer
	ProgramHeapFreeRatioMinimum float32
	ProgramHeapFreeRatioMaximum float32

	// ProgramAssertFailed records a failed assert or test of the old loop.
	ProgramAssertFailed bool

	// ProgramVmOutputWriters are the writers a vm run of this program prints
	// through, one per output mode, made at the first run in the mode.
	ProgramVmOutputWriters [output.ModeCount]*output.Writer

	// ProgramOsprocTraceSink receives each osproc.Run and
	// osproc.RunOutputSplit when the host traces the run, nil otherwise.
	// ProgramOsprocCallPool and ProgramOsprocCommandWords hold the words of
	// the command of one osproc call and are reset when the call starts.
	ProgramOsprocTraceSink    hosttrace.TraceSink
	ProgramOsprocCallPool     stringpool.StringPool
	ProgramOsprocCommandWords []stringpool.StringGid
	// programFileProvider is the provider ProgramHostProviderOf gives when
	// ProgramHostProvider is nil.
	programFileProvider fileprovider.FileSystemProvider
	// ProgramFiles is the file library of the run, its open files and its file
	// log, and ProgramOsLibrary what its opcodes keep on the old loop.
	ProgramFiles     ProgramFileState
	ProgramOsLibrary OsLibraryState

	// ProgramInputValues and ProgramOutputValues hold the operands of the
	// native opcode the old loop runs, sized by RunBuffersPrepare (#407).
	ProgramInputValues  []CXValue
	ProgramOutputValues []CXValue

	// ProgramFormatBuffer is the scratch the print, printf and str conversion
	// opcodes format into, kept between them so they do not allocate (#412).
	ProgramFormatBuffer []byte

	// ProgramCallbackValues hold the operands of the nested loops Callback
	// runs, one set per depth of nesting, and ProgramCallbackDepth counts the
	// loops running. RunBuffersPrepare sizes the first set (#407).
	ProgramCallbackValues []CXCallbackValues
	ProgramCallbackDepth  int

	// ProgramStdin is the one reader read() takes lines from for the whole run,
	// set by ProgramStdinInit, see skycoin/cx#110. Nil reads as end of input.
	ProgramStdin *bufio.Reader

	// ProgramTerminal is the terminal library of the program, its arguments,
	// input and screen.
	ProgramTerminal terminal.ProgramState

	// ProgramNet is the net library of the run, its sockets, batch and clock,
	// set by the executor when the program uses the library, nil otherwise.
	ProgramNet *ProgramNetState

	// ProgramExtensionFunctionUsed records that the program calls a function
	// of a registered library.
	ProgramExtensionFunctionUsed bool

	// ProgramExtensionTurnNeeded records that the program calls a function of a
	// registered library whose state belongs to the process, so it takes turns
	// with the other such programs.
	ProgramExtensionTurnNeeded bool

	// ProgramExtensionLibrariesEnabled marks the registered libraries this run
	// may call, by row of ExtensionLibraries, see
	// ProgramExtensionLibrariesCopy.
	ProgramExtensionLibrariesEnabled []bool

	// ProgramRandomSource is the source of the rand opcodes, seeded by a host
	// that needs the same numbers on every run. Nil
	// takes the global source of math/rand.
	ProgramRandomSource *rand.ChaCha8

	// ProgramStepLimit is the most steps a run may take, 0 for no limit, and
	// ProgramStepCount the steps taken. A step is one expression of the old
	// loop that is not a line marker.
	ProgramStepLimit uint64
	ProgramStepCount uint64

	// ProgramDebugGoStack prints the Go stack of a runtime error, set by cx
	// --debug-go-stack. Never serialized.
	ProgramDebugGoStack bool

	// ProgramSourcePath is the directory imports resolve under, $CXPATH/src.
	// The cx command sets it, and the zero value is /src. Compiler only, never
	// serialized.
	ProgramSourcePath hostpath.Path

	// Used by the REPL and cxgo
	CurrentPackage CXPackageIndex // Represents the currently active package in the REPL or when parsing a CX file.
	ProgramError   error

	// For new CX AST arrays
	// VIOLATION VMSIZE-030: arenas the run reads every step, #418.
	CXAtomicOps []CXAtomicOperator
	CXPackages  []CXPackage
	CXStructs   []CXStruct
	// Then reference the package of function by CxFunction id

	// CxIrState owns this program's IR objects. The program reaches it here until
	// phase 5 of CXProgram passes the state itself, see docs/ObjectModel.md.
	// VIOLATION VMSIZE-031: the managers whose slices the run reads for every operand, #418.
	CxIrState *CxIrState

	// For Initializers
	// OBJMODEL: []CXExpressionGid or CXExpressionGid, phase 5 #347.
	// Now objects held by value, site S0187.
	SysInitExpressions []CXExpression

	// ImportPositions is where each package imports another, for the shadowing
	// errors of #486. Compiler only, never serialized.
	ImportPositions map[CXProgramImportKey]CXProgramImportPosition

	// ImportScoped holds the imports into scope, import . "pkg" and the
	// others of #487. Compiler only, never serialized.
	ImportScoped []CXProgramImportScoped
}
