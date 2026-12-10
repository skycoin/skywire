package cx

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	sourceargs "github.com/skycoin/skycoin-cx/t0-cx-compiler-sourceargs"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-terminal"
	filelog "github.com/skycoin/skycoin-cx/t0-cx-runtime-filelog"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-hostpath"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-output"
	"github.com/skycoin/skycoin-cx/t1-cx-library-terminalos"
	sandbox "github.com/skycoin/skycoin-cx/t1-cx-runtime-sandbox"

	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t1-cx-library-networkbatch"
	"github.com/skycoin/skycoin-cx/t1-cx-runtime-profiling"
	"github.com/skycoin/skycoin-cx/t10-cx-compiler-embedding"
	"github.com/skycoin/skycoin-cx/t10-cx-tools-repl" // thin: only Repl, TargetFunctionName; only user of cxrepl, could merge it here, max tier 11 to 10
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	"github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-extension"
	core "github.com/skycoin/skycoin-cx/t5-cx-runtime-core" // thin: only ExecutorRun, ExecutorMemoryLimitsClamp and the executor names; no depth gain
	"github.com/skycoin/skycoin-cx/t7-cx-runtime-libraries" // thin: only MakeProgram, RegisterPackages; no depth gain
)

// Main runs the cx command with the arguments of the process.
func Main() {
	Run(os.Args[1:])
}

// MainWithLibraries registers the libraries of binding modules and then runs
// the cx command as Main does, so a main package of any module builds a cx
// that calls them, see docs/Wrappinggolanglibraries.md.
func MainWithLibraries(libraries ...extension.Library) {
	for _, library := range libraries {
		if err := extension.LibraryRegister(library); err != nil {
			fmt.Fprintf(os.Stderr, "cx: %s\n", err)
			os.Exit(valuetypes.CXInternalError)
		}
	}
	Main()
}

// Run runs the cx command tree of RootCommand with args. A run that fails
// ends the process with its exit code.
func Run(args []string) {
	commandRun(RootCommand(), args)
}

// ProgramRunOptions are what the host gives a run of ProgramRun. A nil field
// takes what the cx command takes.
type ProgramRunOptions struct {
	// ProgramRunOptionsStdoutWriter and ProgramRunOptionsStderrWriter take
	// the output of the run, os.Stdout and os.Stderr when nil.
	ProgramRunOptionsStdoutWriter io.Writer
	ProgramRunOptionsStderrWriter io.Writer
	// ProgramRunOptionsStdinReader is the input of read() and of the terminal
	// library. Nil reads as the end of input.
	ProgramRunOptionsStdinReader io.Reader
	// ProgramRunOptionsOsprocCommandRun answers osproc.Run in place of a
	// started process. Nil starts a process, as cx does.
	ProgramRunOptionsOsprocCommandRun ast.OsprocCommandRunFunction
	// ProgramRunOptionsStopContext stops the run when it is done, even a run
	// that makes no host calls. The old loop stops before its next step and
	// vm at its next backward jump. The run prints no error and ProgramRun
	// returns valuetypes.CXRuntimeStopped. Nil never stops the run.
	ProgramRunOptionsStopContext context.Context

	// programRunStateRelease ends the part of the run that holds
	// programRunStateLock. ProgramRun sets it.
	programRunStateRelease func()
}

// programRunStateLock is held while a ProgramRun reads or writes the state
// the compiler, the flags of cx and the system libraries share in the
// process: astbuild.AST and the parser, the heap and stack flags in
// opcodetable, the opcode and library switches and the library tables. A run
// lets it go once its program is ready to run, unless the program calls a
// library other than osproc, which holds it until the run ends.
// VIOLATION: state outside State. Owner: t11-cx-command-cx; goes when the compiler and the libraries keep their state per program.
var programRunStateLock sync.Mutex

// ProgramRun compiles and runs the source files of args, which take the
// flags of cx, inside the calling process, and returns the exit code cx would
// end with. Unlike cx it does not lock the OS thread, set GOMAXPROCS, take
// the terminal, profile or start the REPL, and os.Exit in the program ends
// only the program.
//
// ProgramRun may be called from several goroutines at once. The compiles
// take turns, and so do the runs of programs that call a system library
// other than osproc. The other runs, those of programs that use only the
// core and osproc, run at the same time. A run in the graphics build is not
// supported.
func ProgramRun(args []string, options ProgramRunOptions) int {
	programRunStateLock.Lock()
	memoryLimits := programRunMemoryLimitsOf()
	options.programRunStateRelease = sync.OnceFunc(func() {
		astbuild.AST = nil
		networkbatch.NetRunStop()
		programRunMemoryLimitsSet(memoryLimits)
		programRunStateLock.Unlock()
	})
	defer options.programRunStateRelease()
	compileropcodes.LibraryCompilerSet(embedding.Compiler{})
	// parseFlags rewrites args in place.
	return runMain(append([]string(nil), args...), &options)
}

// programRunMemoryLimits are the heap and stack sizes of opcodetable, which
// the flags of a ProgramRun change for its own program only.
type programRunMemoryLimits struct {
	programRunMemoryLimitsHeapInitialSizeBytes valuetypes.Pointer
	programRunMemoryLimitsHeapMaximumSizeBytes valuetypes.Pointer
	programRunMemoryLimitsStackSizeBytes       valuetypes.Pointer
	programRunMemoryLimitsHeapFreeRatioMinimum float32
	programRunMemoryLimitsHeapFreeRatioMaximum float32
}

func programRunMemoryLimitsOf() programRunMemoryLimits {
	return programRunMemoryLimits{opcodetable.HeapSizeInit, opcodetable.HeapSizeMaxBytes, opcodetable.StackSizeBytes, opcodetable.MinHeapFreeRatio, opcodetable.MaxHeapFreeRatio}
}

// programRunMemoryLimitsSet puts limits back into opcodetable. It writes only
// what differs, so a run that reads opcodetable races with nothing when the
// flags set none.
func programRunMemoryLimitsSet(limits programRunMemoryLimits) {
	if programRunMemoryLimitsOf() == limits {
		return
	}
	opcodetable.HeapSizeInit = limits.programRunMemoryLimitsHeapInitialSizeBytes
	opcodetable.HeapSizeMaxBytes = limits.programRunMemoryLimitsHeapMaximumSizeBytes
	opcodetable.StackSizeBytes = limits.programRunMemoryLimitsStackSizeBytes
	opcodetable.MinHeapFreeRatio = limits.programRunMemoryLimitsHeapFreeRatioMinimum
	opcodetable.MaxHeapFreeRatio = limits.programRunMemoryLimitsHeapFreeRatioMaximum
}

// programRunStateShared reports whether prgrm calls a system library whose
// state the process shares, any library but osproc, clock and random, so
// its run holds programRunStateLock to its end.
func programRunStateShared(prgrm *ast.CXProgram) bool {
	for library, used := range prgrm.ProgramLibrariesUsed {
		if used && library != opcodetable.LibraryCodeOsproc && library != opcodetable.LibraryCodeClock && library != opcodetable.LibraryCodeRandom {
			return true
		}
	}
	return false
}

// programRunStopWatch stops prgrm when the stop context of host is done, and
// returns what ends the watch.
func programRunStopWatch(prgrm *ast.CXProgram, host *ProgramRunOptions) func() bool {
	if host == nil || host.ProgramRunOptionsStopContext == nil {
		return func() bool { return true }
	}
	return context.AfterFunc(host.ProgramRunOptionsStopContext, prgrm.ProgramStopRequest)
}

// programRunHostApply gives prgrm the writers, the osproc runner and the
// os.Exit of host. A nil host is the cx command, which keeps the defaults.
func programRunHostApply(prgrm *ast.CXProgram, host *ProgramRunOptions) {
	if host == nil {
		return
	}
	prgrm.ProgramStdoutWriter = host.ProgramRunOptionsStdoutWriter
	prgrm.ProgramStderrWriter = host.ProgramRunOptionsStderrWriter
	prgrm.ProgramOsprocCommandRun = host.ProgramRunOptionsOsprocCommandRun
	prgrm.ProgramExitHaltEnabled = true
}

// programRunStdoutWriterOf and programRunStderrWriterOf return where the
// run of host writes before its program exists.
func programRunStdoutWriterOf(host *ProgramRunOptions) io.Writer {
	if host == nil || host.ProgramRunOptionsStdoutWriter == nil {
		return os.Stdout
	}
	return host.ProgramRunOptionsStdoutWriter
}

func programRunStderrWriterOf(host *ProgramRunOptions) io.Writer {
	if host == nil || host.ProgramRunOptionsStderrWriter == nil {
		return os.Stderr
	}
	return host.ProgramRunOptionsStderrWriter
}

// runMain compiles and runs the source files of args, or starts the REPL,
// and returns the exit code. host is nil for the cx command.
func runMain(args []string, host *ProgramRunOptions) int {
	options, cxArgs, sourceCode, sourceFiles, start, code := runStartCode(args, host)
	defer func() {
		for _, file := range sourceCode {
			_ = file.Close()
		}
	}()
	if !start {
		return code
	}
	if host != nil && (options.replMode || len(sourceCode) == 0) {
		fmt.Fprintln(programRunStderrWriterOf(host), "no source files, and the REPL does not run in process")
		return valuetypes.CXCompilationError
	}

	if run, code := parseProgramCode(options, sourceFilesCompileNames(sourceFiles), sourceCode, host); !run {
		return code
	}

	if options.printAST || checkAST(args) {
		return printProgramAST(options, cxArgs, sourceCode)
	}

	if options.tokenizeMode {
		printTokenize(options, sourceFiles, programRunStdoutWriterOf(host))
		return valuetypes.CXSuccess
	}

	//if strings.Contains(args[0], "tokenize") {
	if checktokenizeMode(args) {
		printTokenize(options, sourceFiles, programRunStdoutWriterOf(host))
		return valuetypes.CXSuccess
	}

	return runProgramCode(options, cxArgs, sourceCode, host)
}

// runProgram runs the parsed program as runProgramCode does and ends the
// process with its exit code when the run fails.
func runProgram(options cxCmdFlags, cxArgs []string, sourceCode []*os.File) {
	if code := runProgramCode(options, cxArgs, sourceCode, nil); code != valuetypes.CXSuccess {
		os.Exit(code)
	}
}

// runProgramCode runs the parsed program, or starts the REPL for the cx
// command, and returns the exit code.
func runProgramCode(options cxCmdFlags, cxArgs []string, sourceCode []*os.File, host *ProgramRunOptions) int {
	stderr := programRunStderrWriterOf(host)
	sandboxRoot, err := hostpath.SandboxRootNew(options.sandbox)
	if err != nil {
		fmt.Fprintf(stderr, "cannot open the sandbox: --sandbox %v\n", err)
		return valuetypes.CXCompilationError
	}
	fileSystem, fileError := sandbox.FileSystemOpen(sandbox.FileSystemBackingName(options.fileSystem), sandboxRoot)
	if fileError != nil {
		fmt.Fprintf(stderr, "cannot open the sandbox: %s\n", fileError.FileErrorText)
		return valuetypes.CXCompilationError
	}
	defer sandbox.FileSystemClose(fileSystem)
	astbuild.AST.ProgramFileSystem = fileSystem
	traceStop, problem := traceStart(astbuild.AST, options.trace)
	if problem != "" {
		fmt.Fprintln(stderr, problem)
		return valuetypes.CXCompilationError
	}
	defer traceStop()
	terminal.ArgsSet(cxArgs)
	if host == nil {
		astbuild.AST.ProgramStdinInit(os.Stdin)
		terminal.ScreenSet(terminalos.ScreenNew())
	} else {
		stdin := host.ProgramRunOptionsStdinReader
		if stdin == nil {
			stdin = strings.NewReader("")
		}
		astbuild.AST.ProgramStdinInit(stdin)
	}

	if host == nil {
		profiling.ProfileStart("run")
		defer profiling.ProfileStop("run")
	}

	executor := ast.CompileTargetExecutorName(options.executor)
	if executor != core.ExecutorAuto && executor != core.ExecutorOld && executor != core.ExecutorVm {
		fmt.Fprintf(stderr, "unknown --executor %q, want auto, old or vm\n", options.executor)
		return valuetypes.CXCompilationError
	}

	if options.replMode || len(sourceCode) == 0 {
		repl.Repl()
		return valuetypes.CXSuccess
	}

	prgrm := astbuild.AST
	stopWatchEnd := programRunStopWatch(prgrm, host)
	defer stopWatchEnd()
	plan := core.ExecutorRunPlanBuild(prgrm, executor)
	if host != nil && !programRunStateShared(prgrm) {
		// From here the run reads only prgrm, so other runs may start.
		host.programRunStateRelease()
	}
	code := core.ExecutorRunPlanRun(prgrm, &plan, cxArgs)
	for _, runEnd := range ast.ExtensionRunEnds {
		runEnd()
	}
	if host == nil {
		// A program that ends in raw mode leaves the terminal as it found it.
		terminal.ScreenRawSet(false)
	}
	return int(code)
}

// runStart reads the flags and sets up the program state for args as
// runStartCode does, for the cx command, which runs on the main thread for
// the graphics library. It ends the process when the flags are wrong.
func runStart(args []string) (options cxCmdFlags, cxArgs []string, sourceCode []*os.File, sourceFiles []hostpath.SourceFile, start bool) {
	runtime.LockOSThread()

	runtime.GOMAXPROCS(2)

	options, cxArgs, sourceCode, sourceFiles, start, code := runStartCode(args, nil)
	if code != valuetypes.CXSuccess {
		os.Exit(code)
	}
	return options, cxArgs, sourceCode, sourceFiles, start
}

// runStartCode reads the flags and sets up the program state for args, the
// part of a run before parsing. It returns false when there is nothing to
// run, with the exit code. host is nil for the cx command.
func runStartCode(args []string, host *ProgramRunOptions) (options cxCmdFlags, cxArgs []string, sourceCode []*os.File, sourceFiles []hostpath.SourceFile, start bool, code int) {
	stderr := programRunStderrWriterOf(host)
	options = defaultCmdFlags()

	if code, parsed := parseFlags(&options, args, stderr); !parsed {
		return options, nil, nil, nil, false, code
	}

	/*
		Checking if CXPATH is set, either by setting an environment variable
		 or by setting the `--cxpath` flag.
	*/
	sourceDirectory, cxPathError := WorkspaceSourceDirectory(options)
	if cxPathError != nil {
		fmt.Fprintln(stderr, "cx:", cxPathError)
	}

	/*
		checkHelp checks  for command line argument string "help"
		if exits print help
		$cx help
	*/
	if checkHelp(args) {
		commandHelpPrint()
		return options, nil, nil, nil, false, valuetypes.CXSuccess
	}

	/*
		options.printVersion checks for flags string "version"
		if exits print cx version
		$cx --version
		$cx -v
	*/
	if options.printVersion {
		printVersion(programRunStdoutWriterOf(host))
		return options, nil, nil, nil, false, valuetypes.CXSuccess
	}

	/*
		checkversion checks  for command line argument string "version"
		if exits print version
		$cx version
	*/
	if checkversion(args) {
		printVersion(programRunStdoutWriterOf(host))
		return options, nil, nil, nil, false, valuetypes.CXSuccess
	}

	/*
		options.printEnv checks for flags string "env"
		if exits print cx env
		$cx --env
	*/
	if options.printEnv {
		printEnv(programRunStdoutWriterOf(host))
		return options, nil, nil, nil, false, valuetypes.CXSuccess
	}

	/*
		checkenv checks  for command line argument string "env"
		if exits print env
		$cx env
	*/
	if checkenv(args) {
		printEnv(programRunStdoutWriterOf(host))
		return options, nil, nil, nil, false, valuetypes.CXSuccess
	}

	/*
		options.debugFileAccess prints open/close file events"
		$cx --debug-file-access
		$cx -Df
	*/
	if options.debugFileAccess {
		filelog.Enable(true)
	}

	/*
		options.initialHeap checks for flags string "heap-initial"
		$cx --heap-initial
	*/
	if options.initialHeap != "" {
		opcodetable.HeapSizeInit = parseMemoryString(options.initialHeap)
	}

	/*
		options.maxHeap checks for flags string "maxHeap"
		$cx --maxHeap
	*/
	if options.maxHeap != "" {
		opcodetable.HeapSizeMaxBytes = parseMemoryString(options.maxHeap)
		if opcodetable.HeapSizeMaxBytes < opcodetable.HeapSizeInit {
			// Then HeapSizeMaxBytes overrides HeapSizeInit's value.
			opcodetable.HeapSizeInit = opcodetable.HeapSizeMaxBytes
		}
	}

	if options.stackSizeText != "" {
		opcodetable.StackSizeBytes = parseMemoryString(options.stackSizeText)
	}
	// Memory stays below constants.EscapeOffsetFlag.
	core.ExecutorMemoryLimitsClamp()

	/*
		options.minHeapFreeRatio checks for flags string "--min-heap-free"
		$cx --min-heap-free
	*/
	if options.minHeapFreeRatio != float64(0) {
		opcodetable.MinHeapFreeRatio = float32(options.minHeapFreeRatio)
	}

	/*
		options.maxHeapFreeRatio checks for flags string "--max-heap-free"
		$cx --max-heap-free
	*/
	if options.maxHeapFreeRatio != float64(0) {
		opcodetable.MaxHeapFreeRatio = float32(options.maxHeapFreeRatio)
	}

	// options, file pointers, filenames
	cxArgs, sourceFiles, sourceCode, err := sourceargs.ProjectDirectoryParse(commandLine.Args(), true, hostpath.SourceFileInDirectoryNew)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return options, nil, nil, nil, false, valuetypes.CXCompilationError
	}

	// Propagate some options out to other packages.
	profiling.DebugProfileRate = options.debugProfile

	profiling.DebugProfile = profiling.DebugProfileRate > 0

	// Init 4-9 run here, after the flags, so the heap flags size the program.
	// Init 1-3 are package vars (see the VIOLATION comments).
	// Init 4-6: the constants of cx, os, net, gl, glfw and al, and the compiler of sys/compiler.
	embedding.LibrariesPrepare()
	// Init 7: actions.AST, the program state
	// OBJMODEL: state.CXProgramMng.CXProgramAlloc(), phase 4 #371.
	// Also state.CXProgramMng.CXProgramRelease(gid), phase 4 #371. Site S0062 S0063.
	astbuild.AST = libraries.ProgramMake()
	// Init 8: native packages in the program and the global opcode tables
	libraries.PackagesRegister(astbuild.AST)
	programRunHostApply(astbuild.AST, host)
	astbuild.AST.ProgramSourcePath = sourceDirectory
	astbuild.AST.ProgramDebugGoStack = options.debugGoStack
	astbuild.AST.CxIrState.CxIrStateCompileTarget.CompileTargetExecutor = ast.CompileTargetExecutorName(options.executor)
	// Init 9: built-in opcode and operator tables

	enableList, disableList := extensionLibrariesLeaveOut(options.enable), extensionLibrariesLeaveOut(options.disable)
	extension.LibrariesEnabledSet(options.enable, options.disable)
	enabled, operations, problem := librariesEnabledParse(enableList)
	if problem == "" {
		problem = librariesDisabledApply(disableList, &enabled, &operations)
	}
	if problem != "" {
		fmt.Fprintln(stderr, problem)
		return options, nil, sourceCode, nil, false, valuetypes.CXCompilationError
	}
	astbuild.AST.ProgramLibrariesEnabled = enabled
	astbuild.AST.ProgramOperationsEnabled = operations
	mode, found := output.ModeByName(output.ModeName(options.outputMode))
	if !found {
		fmt.Fprintf(stderr, "unknown --output-mode %q, want batch, instant or thread\n", options.outputMode)
		return options, nil, sourceCode, nil, false, valuetypes.CXCompilationError
	}
	astbuild.AST.ProgramOutputMode = mode
	if problem := netModeSet(options); problem != "" {
		fmt.Fprintln(stderr, problem)
		return options, nil, sourceCode, nil, false, valuetypes.CXCompilationError
	}

	return options, cxArgs, sourceCode, sourceFiles, true, valuetypes.CXSuccess
}
