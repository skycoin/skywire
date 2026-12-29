package cx

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	"github.com/skycoin/skycoin-cx/t0-cx-core-output"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	sourceargs "github.com/skycoin/skycoin-cx/t0-cx-host-sourceargs"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t2-cx-host-sandboxfiles"
	filelog "github.com/skycoin/skycoin-cx/t0-cx-runtime-filelog"
	"github.com/skycoin/skycoin-cx/t1-cx-host-terminalos"

	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t1-cx-runtime-profiling"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	hostabilive "github.com/skycoin/skycoin-cx/t2-cx-host-hostabilive"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-command-compilehost"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	"github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-extension"
	"github.com/skycoin/skycoin-cx/t6-cx-command-programrun"
	"github.com/skycoin/skycoin-cx/t6-cx-library-registry" // thin: only MakeProgram, RegisterPackages; no depth gain
	"github.com/skycoin/skycoin-cx/t7-cx-command-embedding"
	"github.com/skycoin/skycoin-cx/t7-cx-tools-repl" // thin: only Repl, TargetFunctionName; only user of cxrepl, could merge it here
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
	libraryBuiltInRegister()
	commandRun(RootCommand(), args)
}

// programRunStateLock is held while a ProgramRun reads or writes the state
// the compiler, the flags of cx and some system libraries share in the
// process: astbuild.AST and the parser, the heap and stack flags in
// opcodetable, the opcode and library switches and the library tables. A run
// lets it go once its program is ready to run, unless
// programRunStateShared, which holds it until the run ends.
// VIOLATION: state outside State. Owner: t8-cx-command-cx; goes when the compiler and the libraries keep their state per program.
var programRunStateLock sync.Mutex

// programRunExtensionTurn holds one value while a program runs that calls
// registered functions of a library with one state per process, which
// ast.ExtensionRunEnds clear. A library of LibraryProgramsConcurrent keeps its
// state per program, and its programs take no turn.
// VIOLATION: state outside State. Owner: t8-cx-command-cx; goes when the registered libraries keep their state per program.
var programRunExtensionTurn = make(chan struct{}, 1)

// ProgramRun compiles and runs the source files of args, which take the
// flags of cx, inside the calling process, and returns the exit code cx would
// end with. Unlike cx it does not lock the OS thread, set GOMAXPROCS, take
// the terminal, profile or start the REPL, and os.Exit in the program ends
// only the program.
//
// ProgramRun may be called from several goroutines at once. The compiles
// take turns. The runs of programs go on at the same time, each with its own
// open files, file log, sockets, arguments, input, screen and library objects,
// see docs/RunState.md. A program that uses the compiler, cxshell or graphics
// library, or files in localstorage, runs
// alone, so no other program starts before it ends. Programs that call
// registered functions take turns with each other, except those that call only
// libraries of extension.Library.LibraryProgramsConcurrent.
// A run in the graphics build is not supported.
func ProgramRun(args []string, options ProgramRunOptions) int {
	libraryBuiltInRegister()
	programRunStateLock.Lock()
	memoryLimits, fileLogEnabled := programRunMemoryLimitsOf(), filelog.Enabled()
	options.programRunStateRelease = sync.OnceFunc(func() {
		astbuild.AST = nil
		programRunMemoryLimitsSet(memoryLimits)
		filelog.Enable(fileLogEnabled)
		programRunStateLock.Unlock()
	})
	defer options.programRunStateRelease()
	compileropcodes.LibraryCompilerSet(embedding.Compiler{})
	// parseFlags rewrites args in place.
	return runMain(append([]string(nil), args...), &options)
}

// programRunStateShared reports whether prgrm calls a system library whose
// state the process shares, so its run holds programRunStateLock to its end.
// Files in localstorage are such state, as each program writes back its whole
// copy of them.
func programRunStateShared(prgrm *ast.CXProgram) bool {
	for library, used := range prgrm.ProgramLibrariesUsed {
		switch library {
		case opcodetable.LibraryCodeNet, opcodetable.LibraryCodeTerminal, opcodetable.LibraryCodeOsproc, opcodetable.LibraryCodeCipher, opcodetable.LibraryCodeReflect, opcodetable.LibraryCodeSerialize, opcodetable.LibraryCodeMeta, opcodetable.LibraryCodeCxir, opcodetable.LibraryCodeClock, opcodetable.LibraryCodeRandom, opcodetable.LibraryCodeHostAbi:
		case opcodetable.LibraryCodeFile:
			if used && prgrm.ProgramFileSystem != nil && prgrm.ProgramFileSystem.FileSystemName() == sandbox.FileSystemLogName(sandbox.FileSystemBackingLocalStorage) {
				return true
			}
		default:
			if used {
				return true
			}
		}
	}
	return false
}

// programRunExtensionStart waits for the turn of prgrm when it, or a program
// it compiles, may call registered functions of a library with one state per
// process. It returns what ends the use of the registered libraries, and false
// when the host stopped the run before its turn.
func programRunExtensionStart(prgrm *ast.CXProgram, host *ProgramRunOptions) (end func(), started bool) {
	turnNeeded := prgrm.ProgramExtensionTurnNeeded || prgrm.ProgramLibrariesUsed[opcodetable.LibraryCodeCompiler]
	if !turnNeeded && !prgrm.ProgramExtensionFunctionUsed {
		return func() {}, true
	}
	programEnd := func() {
		for _, programRunEnd := range ast.ExtensionProgramRunEnds {
			programRunEnd(prgrm)
		}
	}
	if !turnNeeded {
		return programEnd, true
	}
	var stopped <-chan struct{}
	if host != nil && host.ProgramRunOptionsStopContext != nil {
		stopped = host.ProgramRunOptionsStopContext.Done()
	}
	previous := prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeLibraryTurnWait)
	select {
	case programRunExtensionTurn <- struct{}{}:
	case <-stopped:
		prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeEndedStopRequest)
		return nil, false
	}
	prgrm.CxRunState.CxRunStateCodeSet(previous)
	return func() {
		programEnd()
		for _, runEnd := range ast.ExtensionRunEnds {
			runEnd()
		}
		<-programRunExtensionTurn
	}, true
}

// programRunStopWatch stops prgrm when the stop context of host is done, and
// returns what ends the watch.
func programRunStopWatch(prgrm *ast.CXProgram, host *ProgramRunOptions) func() bool {
	if host == nil || host.ProgramRunOptionsStopContext == nil {
		return func() bool { return true }
	}
	return context.AfterFunc(host.ProgramRunOptionsStopContext, prgrm.ProgramStopRequest)
}

// programRunHostApply gives prgrm the writers and the osproc runner of host.
// A nil host is the cx command, which keeps the defaults.
func programRunHostApply(prgrm *ast.CXProgram, host *ProgramRunOptions) {
	if host == nil {
		return
	}
	prgrm.ProgramStdoutWriter = host.ProgramRunOptionsStdoutWriter
	prgrm.ProgramStderrWriter = host.ProgramRunOptionsStderrWriter
	prgrm.ProgramOsprocCommandRun = host.ProgramRunOptionsOsprocCommandRun
	if host.ProgramRunOptionsStateReader != nil {
		host.ProgramRunOptionsStateReader.programRunStateReaderStart(&prgrm.CxRunState)
	}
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
func runMain(args []string, host *ProgramRunOptions) (code int) {
	// The edge of the compile. runProgramCode is the edge of the run.
	defer assert.RunInvariantCatch(func(failure *assert.RunInvariantFailure) {
		code = int(programrun.RunInvariantFailurePrint(programRunStderrWriterOf(host), failure))
	})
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
func runProgramCode(options cxCmdFlags, cxArgs []string, sourceCode []*os.File, host *ProgramRunOptions) (code int) {
	prgrm := astbuild.AST
	defer assert.RunInvariantCatch(func(failure *assert.RunInvariantFailure) {
		prgrm.ProgramTerminal.ScreenRawSet(false)
		code = int(programrun.RunInvariantFailureEnd(prgrm, failure))
	})
	stderr := programRunStderrWriterOf(host)
	if host != nil && host.ProgramRunOptionsFileSystem != nil {
		astbuild.AST.ProgramFileSystem = host.ProgramRunOptionsFileSystem
	} else {
		sandboxRoot, err := hostpath.SandboxRootNew(options.sandbox)
		if err != nil {
			fmt.Fprintf(stderr, "cannot open the sandbox: --sandbox %v\n", err)
			return valuetypes.CXCompilationError
		}
		fileSystem, fileError := sandboxfiles.FileSystemOpen(sandbox.FileSystemBackingName(options.fileSystem), sandboxRoot)
		if fileError != nil {
			fmt.Fprintf(stderr, "cannot open the sandbox: %s\n", fileError.FileErrorText)
			return valuetypes.CXCompilationError
		}
		defer sandboxfiles.FileSystemClose(fileSystem)
		astbuild.AST.ProgramFileSystem = fileSystem
	}
	traceStop, problem := traceStart(astbuild.AST, options.trace)
	if problem != "" {
		fmt.Fprintln(stderr, problem)
		return valuetypes.CXCompilationError
	}
	defer traceStop()
	hostAbiRecordEnd, problem := hostAbiRecordStart(astbuild.AST, options)
	if problem != "" {
		fmt.Fprintln(stderr, problem)
		return valuetypes.CXCompilationError
	}
	programTerminal := &astbuild.AST.ProgramTerminal
	programTerminal.ArgsSet(cxArgs)
	if host == nil {
		astbuild.AST.ProgramStdinInit(os.Stdin)
		programTerminal.ScreenSet(terminalos.ScreenNew())
	} else {
		stdin := host.ProgramRunOptionsStdinReader
		if stdin == nil {
			stdin = strings.NewReader("")
		}
		astbuild.AST.ProgramStdinInit(stdin)
		programTerminal.ScreenHostSet(host.ProgramRunOptionsScreen)
	}

	if host == nil {
		if profiling.DebugProfile {
			prgrm.CxRunState.CxRunStateProfileStart(hostabilive.ClockMonotonicMake())
			defer runStateProfilePrint(os.Stdout, &prgrm.CxRunState)
		}
		profiling.ProfileStart("run")
		defer profiling.ProfileStop("run")
	}

	executor := ast.CompileTargetExecutorName(options.executor)
	if executor != programrun.ExecutorAuto && executor != programrun.ExecutorOld && executor != programrun.ExecutorVm {
		fmt.Fprintf(stderr, "unknown --executor %q, want auto, old or vm\n", options.executor)
		return valuetypes.CXCompilationError
	}

	if options.replMode || len(sourceCode) == 0 {
		repl.Repl()
		return valuetypes.CXSuccess
	}

	plan := programrun.ExecutorRunPlanBuild(prgrm, executor)
	if host != nil && !programRunStateShared(prgrm) {
		// From here the run reads only prgrm, so other runs may start.
		host.programRunStateRelease()
	}
	// The watch starts here, as a stop also wakes the net library of the plan.
	stopWatchEnd := programRunStopWatch(prgrm, host)
	defer stopWatchEnd()
	extensionEnd, started := programRunExtensionStart(prgrm, host)
	if !started {
		return valuetypes.CXRuntimeStopped
	}
	func() {
		defer extensionEnd()
		code = int(programrun.ExecutorRunPlanRun(prgrm, &plan, cxArgs))
	}()
	// A program that ends in raw mode leaves its screen as it found it.
	programTerminal.ScreenRawSet(false)
	if problem := hostAbiRecordEnd(); problem != "" {
		fmt.Fprintln(stderr, problem)
		if code == valuetypes.CXSuccess {
			return valuetypes.CXRuntimeError
		}
	}
	return code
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

	// parseFlags has refused malformed sizes. The cap comes first, as it
	// limits the initial heap.
	if options.maxHeap != "" {
		opcodetable.HeapSizeMaxBytes = memorySizeLimit(stderr, "heap-max", options.maxHeap, opcodetable.EscapeOffsetFlag/2)
	}
	if options.initialHeap != "" {
		opcodetable.HeapSizeInit = memorySizeLimit(stderr, "heap-initial", options.initialHeap, opcodetable.HeapSizeMaxBytes)
	}
	if options.stackSizeText != "" {
		opcodetable.StackSizeBytes = memorySizeLimit(stderr, "stack-size", options.stackSizeText, opcodetable.EscapeOffsetFlag/4)
	}
	// Memory stays below constants.EscapeOffsetFlag.
	programrun.ExecutorMemoryLimitsClamp()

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
	astbuild.AST = registry.ProgramMake()
	// Init 8: native packages in the program and the global opcode tables
	registry.PackagesRegister(astbuild.AST)
	programRunHostApply(astbuild.AST, host)
	astbuild.AST.ProgramSourcePath = sourceDirectory
	astbuild.AST.ProgramDebugGoStack = options.debugGoStack
	astbuild.AST.ProgramFileLogEnable(options.debugFileAccess)
	compilehost.CompileHostProvide(astbuild.AST)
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
	astbuild.AST.ProgramExtensionLibrariesCopy()
	astbuild.AST.ProgramLibrariesEnabled = enabled
	astbuild.AST.ProgramOperationsEnabled = operations
	mode, found := output.ModeByName(output.ModeName(options.outputMode))
	if !found {
		fmt.Fprintf(stderr, "unknown --output-mode %q, want batch, instant or thread\n", options.outputMode)
		return options, nil, sourceCode, nil, false, valuetypes.CXCompilationError
	}
	astbuild.AST.ProgramOutputMode = mode
	netSource, problem := netSourceOf(options)
	if problem != "" {
		fmt.Fprintln(stderr, problem)
		return options, nil, sourceCode, nil, false, valuetypes.CXCompilationError
	}

	astbuild.AST.CxRunState.CxRunStateNetSource = netSource

	return options, cxArgs, sourceCode, sourceFiles, true, valuetypes.CXSuccess
}
