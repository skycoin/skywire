package cx

import (
	"flag"
	"fmt"
	"go/build"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-buildversion"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-hostpath"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t1-cx-library-networkbatch"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	core "github.com/skycoin/skycoin-cx/t5-cx-runtime-core" // thin: only ExecutorAuto; no depth gain
)

type cxCmdFlags struct {
	baseOutput       bool
	lexerOutput      string
	replMode         bool
	printVersion     bool
	printEnv         bool
	printAST         bool
	tokenizeMode     bool
	initialHeap      string
	maxHeap          string
	stackSizeText    string
	minHeapFreeRatio float64
	maxHeapFreeRatio float64
	cxpath           string
	sandbox          string
	fileSystem       string
	executor         string
	enable           string
	disable          string
	outputMode       string
	netRecord        string
	netReplay        string
	trace            string

	// Debug flags for the CX developers
	debugFileAccess bool
	debugProfile    int
	debugGoStack    bool
}

func defaultCmdFlags() cxCmdFlags {
	return cxCmdFlags{
		baseOutput:      false,
		lexerOutput:     "",
		replMode:        false,
		printEnv:        false,
		printVersion:    false,
		debugFileAccess: false,
		debugProfile:    0,
		executor:        string(core.ExecutorAuto),
	}
}

// VIOLATION: state outside State. Owner: t11-cx-command-cx; moves to ConfigMng in phase 2.
var commandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)

// flagAlias is a second name of a flag of cx, as -hi of -heap-initial.
type flagAlias struct {
	flagAliasName   string
	flagAliasTarget string
}

// flagAliases are the second names of the flags of cx. The help shows a one
// letter alias as the short form of its flag.
var flagAliases = []flagAlias{
	{"v", "version"},
	{"l", "lexer"},
	{"r", "repl"},
	{"hi", "heap-initial"},
	{"hm", "heap-max"},
	{"ss", "stack-size"},
	{"Df", "debug-file-access"},
	{"Dp", "debug-profile"},
}

func appendDash(args []string) {

	for k, v := range args {
		switch v {
		case "version":
			args[k] = "-version"
		case "ast":
			args[k] = "-ast"
		}
	}
}

// parseFlags reads the flags of args into options on a new commandLine, so
// a process may run it more than once. It reports false when the flags ask
// for the help or are wrong, with the exit code, and writes the flag errors
// to stderr.
func parseFlags(options *cxCmdFlags, args []string, stderr io.Writer) (code int, parsed bool) {
	if len(args) <= 0 {
		options.replMode = true
	}

	appendDash(args)
	commandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	commandLine.SetOutput(stderr)
	flagsDefine(commandLine, options)
	// The cobra help and usage of RootCommand replace those of package flag.
	commandLine.Usage = func() {}
	switch err := commandLine.Parse(args); {
	case err == flag.ErrHelp:
		commandHelpPrint()
		return 0, false
	case err != nil:
		commandUsagePrint()
		return 2, false
	}
	return 0, true
}

// flagsDefine registers the flags of cx and their aliases on commandLine,
// with options holding their values.
func flagsDefine(commandLine *flag.FlagSet, options *cxCmdFlags) {
	commandLine.BoolVar(&options.printVersion, "version", options.printVersion, "Print the CX version and exit")
	commandLine.BoolVar(&options.printEnv, "env", options.printEnv, "Print the CX environment (GOROOT, GOPATH, CX version, binary location) and exit")
	commandLine.BoolVar(&options.printAST, "ast", options.printAST, "Print the AST of the source files instead of running them")
	commandLine.BoolVar(&options.tokenizeMode, "lexer", options.tokenizeMode, "Print the lexer tokens of the first source file instead of running it")
	commandLine.StringVar(&options.lexerOutput, "lexer-output", options.lexerOutput, "File that -lexer writes the tokens to instead of stdout")

	commandLine.BoolVar(&options.replMode, "repl", options.replMode, "Compile the source files, then start a read-eval-print loop instead of running main")
	commandLine.StringVar(&options.initialHeap, "heap-initial", options.initialHeap, "Initial heap size of the CX virtual machine in bytes. The suffixes G, M and K (or g, m and k) mean gigabytes, megabytes and kilobytes.")
	commandLine.StringVar(&options.maxHeap, "heap-max", options.maxHeap, "Heap cap of the CX virtual machine, 64M by default, in the units of -heap-initial. The heap is allocated once at this size when the program loads, a program that needs more stops with an out of memory error, and cx build stores the cap in the built program. A -heap-max below -heap-initial lowers the initial heap to it.")
	commandLine.StringVar(&options.stackSizeText, "stack-size", options.stackSizeText, "Stack size of the CX virtual machine, in the units of -heap-initial")
	commandLine.Float64Var(&options.minHeapFreeRatio, "min-heap-free", options.minHeapFreeRatio, "Fraction of the heap, from 0.0 to 1.0, kept free after a garbage collection. The heap grows when less is free. 0 keeps the default of 0.4.")
	commandLine.Float64Var(&options.maxHeapFreeRatio, "max-heap-free", options.maxHeapFreeRatio, "Fraction of the heap, from 0.0 to 1.0, that may be free after a garbage collection. The heap shrinks when more is free. 0 keeps the default of 0.7.")
	commandLine.StringVar(&options.cxpath, "cxpath", options.cxpath, "Workspace directory, used instead of the CXPATH environment variable")
	commandLine.StringVar(&options.sandbox, "sandbox", options.sandbox, "Directory a running program's file opcodes are confined to. Program paths must be relative and stay inside it. Defaults to the working directory.")
	commandLine.StringVar(&options.fileSystem, "file-system", options.fileSystem, "Backing of the file opcodes: os, the host directory --sandbox names, or memory, a ram disk that starts empty. Defaults to os, and to memory under js/wasm. A program gives the same results on both.")
	commandLine.StringVar(&options.executor, "executor", options.executor, "Loop that runs the program: auto runs it on the flat vm when every function lowers and on the old loop otherwise, old and vm force one loop. vm fails on a program that does not lower.")
	commandLine.StringVar(&options.enable, "enable", options.enable, "System libraries and library operations the program may call, a comma separated list of the libraries file, net, osproc, cipher, terminal, clock (sys/time), random (the rand functions) and graphics (sys/gl, sys/glfw, sys/gltext, sys/al) and of single operations such as cipher.HashStateNew. terminal is enabled by default. A program that uses an operation that is not enabled is refused before it runs, and a call into osproc that is not enabled is the runtime error CX_RUNTIME_LIBRARY_DISABLED. See System libraries in LanguageGuide.md.")
	commandLine.StringVar(&options.disable, "disable", options.disable, "System libraries and library operations the program may not call, in the form of --enable, applied after it, such as terminal or terminal.InputLineRead. See System libraries in LanguageGuide.md.")
	commandLine.StringVar(&options.outputMode, "output-mode", "batch", "How the prints of a vm run, an image or a native executable reach the terminal: batch writes when the output buffer fills, at os.OutputFlush and at exit, instant writes every print, thread hands every print to a second thread that writes it. cx build stores it in the program. The old loop writes every print. See Output modes in LanguageGuide.md.")
	commandLine.StringVar(&options.netRecord, "net-record", options.netRecord, "Write every batch of the net library to this replay record, see docs/Networking.md")
	commandLine.StringVar(&options.netReplay, "net-replay", options.netReplay, "Run the net library from this replay record and open no socket, see docs/Networking.md")
	commandLine.StringVar(&options.trace, "trace", options.trace, "Append every host command of the run and every osproc run, with its time and, for a file the run writes, the content before and after, to this file in the text form of t1-cx-runtime-hosttrace. Off by default, and then nothing is traced.")

	// Debug flags
	commandLine.BoolVar(&options.debugFileAccess, "debug-file-access", options.debugFileAccess, "Print each file the compiler opens, creates or stats")
	commandLine.IntVar(&options.debugProfile, "debug-profile", options.debugProfile, "Print the time of each compile and run phase, and write CPU and heap profiles of parsing to <cx binary>_parse_cpu.pprof and _parse_mem.pprof at this many CPU samples per second. View them with go tool pprof.")
	commandLine.BoolVar(&options.debugGoStack, "debug-go-stack", options.debugGoStack, "Print the Go stack of a CX runtime error, to debug cx itself")

	for _, alias := range flagAliases {
		commandLine.Var(commandLine.Lookup(alias.flagAliasTarget).Value, alias.flagAliasName, "alias for -"+alias.flagAliasTarget)
	}
}

func printVersion(stdout io.Writer) {
	fmt.Fprintf(stdout, "CX version %v %v/%v\n", buildversion.Version(), runtime.GOOS, runtime.GOARCH)
}

func checkHelp(args []string) bool {
	if len(args) > 0 && command(args[0], "help") {
		return true
	}
	return false
}

func checkversion(args []string) bool {
	if len(args) > 0 && command(args[0], "version") {
		return true
	}
	return false
}

func checkenv(args []string) bool {
	if len(args) > 0 && command(args[0], "env") {
		return true
	}
	return false
}

func checkAST(args []string) bool {
	if len(args) > 0 && command(args[0], "ast") {
		return true
	}
	return false
}

func checktokenizeMode(args []string) bool {
	if len(args) > 0 && command(args[0], "tokenize") {
		return true
	}
	return false
}

func printEnv(stdout io.Writer) {
	ex, _ := os.Executable()

	fmt.Fprintln(stdout, "GOROOT: ", runtime.GOROOT())
	fmt.Fprintln(stdout, "GOPATH: ", build.Default.GOPATH)
	fmt.Fprintln(stdout, "GOBIN: ", os.Getenv("GOBIN"))
	fmt.Fprintln(stdout, "GO version: ", runtime.Version())
	fmt.Fprintln(stdout, "Operating system: ", runtime.GOOS)
	fmt.Fprintln(stdout, "CX version: ", buildversion.Version())
	fmt.Fprintln(stdout, "CX binary location: ", filepath.Dir(ex))
}

// command reports whether arg names the subcommand, with or without leading
// dashes, so a file path containing subcommandName is not taken for it.
func command(arg, subcommandName string) bool {
	return strings.TrimLeft(arg, "-") == subcommandName
}

// librariesEnabledParse returns the system libraries and the library
// operations the --enable list names, with the libraries enabled by default,
// or the problem with it. An entry is a library name, which enables every
// operation of the library, or one operation, cipher.HashStateNew (decision
// D119).
func librariesEnabledParse(list string) (enabled [opcodetable.LibraryCount]bool, operations opcodetable.OpcodeSet, problem string) {
	for _, library := range opcodetable.LibraryTable {
		enabled[library.LibraryCode] = library.LibraryEnabledDefault
	}
	for _, libraryName := range strings.Split(list, ",") {
		libraryName = strings.TrimSpace(libraryName)
		if libraryName == "" {
			continue
		}
		if library, found := opcodetable.LibraryByName(syspackages.PackageLibraryName(libraryName)); found {
			enabled[library.LibraryCode] = true
			continue
		}
		if code, found := opcodetable.LibraryOperationByName(opcodetable.LibraryOperationEnableName(libraryName)); found {
			operations.OpcodeSetAdd(code)
			continue
		}
		return enabled, operations, fmt.Sprintf("unknown library or operation %q in --enable, the libraries are %s, and an operation is a library and a function, as cipher.HashStateNew", libraryName, strings.Join(libraryNames(), ", "))
	}
	return enabled, operations, ""
}

// netModeSet sets where the net library takes its batches from, by
// --net-record and --net-replay, and returns a problem when both are given
// or the record is not a valid host path.
func netModeSet(options cxCmdFlags) string {
	networkbatch.NetRunMode, networkbatch.NetRunRecordPath = networkbatch.NetModeLive, hostpath.NetReplayRecordFile{}
	var mode networkbatch.NetMode
	var flagName, recordPathText string
	switch {
	case options.netRecord != "" && options.netReplay != "":
		return "--net-record and --net-replay cannot both be given"
	case options.netRecord != "":
		mode, flagName, recordPathText = networkbatch.NetModeRecord, "--net-record", options.netRecord
	case options.netReplay != "":
		mode, flagName, recordPathText = networkbatch.NetModeReplay, "--net-replay", options.netReplay
	default:
		return ""
	}
	recordFile, err := hostpath.NetReplayRecordFileNew(recordPathText)
	if err != nil {
		return fmt.Sprintf("%s: %v", flagName, err)
	}
	networkbatch.NetRunMode, networkbatch.NetRunRecordPath = mode, recordFile
	return ""
}

// librariesDisabledApply takes the libraries and operations the --disable
// list names out of enabled and operations, or returns the problem with it.
// Disabling one operation of a library enabled whole keeps its other
// operations (decision D142).
func librariesDisabledApply(list string, enabled *[opcodetable.LibraryCount]bool, operations *opcodetable.OpcodeSet) string {
	for _, libraryName := range strings.Split(list, ",") {
		libraryName = strings.TrimSpace(libraryName)
		if libraryName == "" {
			continue
		}
		if library, found := opcodetable.LibraryByName(syspackages.PackageLibraryName(libraryName)); found {
			enabled[library.LibraryCode] = false
			operations.OpcodeSetLibraryRemove(library.LibraryCode)
			continue
		}
		if code, found := opcodetable.LibraryOperationByName(opcodetable.LibraryOperationEnableName(libraryName)); found {
			library := opcodetable.OpcodeLibraryOf(code)
			if enabled[library] && opcodetable.LibraryFunctionCallDefined(library) {
				// osproc.Run is a library call, which runs only while the whole library is enabled.
				return fmt.Sprintf("%q in --disable cannot leave the rest of library %s enabled, as osproc.Run needs all of it, so name the operations it needs in --enable instead", libraryName, opcodetable.LibraryNameOf(library))
			}
			if enabled[library] {
				enabled[library] = false
				operations.OpcodeSetLibraryAdd(library)
			}
			operations.OpcodeSetRemove(code)
			continue
		}
		return fmt.Sprintf("unknown library or operation %q in --disable, the libraries are %s, and an operation is a library and a function, as terminal.InputLineRead", libraryName, strings.Join(libraryNames(), ", "))
	}
	return ""
}

// libraryNames returns the names of every system library.
func libraryNames() []string {
	var names []string
	for _, known := range opcodetable.LibraryTable {
		names = append(names, string(known.LibraryName))
	}
	return names
}

// extensionLibrariesLeaveOut returns list, an --enable or --disable list,
// without the libraries binding modules registered, which
// extension.LibrariesEnabledSet takes.
func extensionLibrariesLeaveOut(list string) string {
	var kept []string
	for _, libraryName := range strings.Split(list, ",") {
		if ast.ExtensionLibraryByName(syspackages.PackageLibraryName(strings.TrimSpace(libraryName))) < 0 {
			kept = append(kept, libraryName)
		}
	}
	return strings.Join(kept, ",")
}
