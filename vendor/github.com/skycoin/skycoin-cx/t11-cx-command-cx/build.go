package cx

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	filelog "github.com/skycoin/skycoin-cx/t0-cx-runtime-filelog"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	sandbox "github.com/skycoin/skycoin-cx/t1-cx-runtime-sandbox"
	"github.com/skycoin/skycoin-cx/t1-cx-tools-corearchive"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	core "github.com/skycoin/skycoin-cx/t5-cx-runtime-core"
)

// buildCommand is the first argument of cx that builds an executable, see
// "cx build" in README.md.
const buildCommand = "build"

// buildCoreName starts the file name of every core binary, see
// buildCoreFileName.
const buildCoreName = string(corearchive.CoreName)

// buildOptions holds the flags of cx build. buildOptionsCompile are the
// arguments left for the compiler, the source files and the cx flags.
type buildOptions struct {
	buildOptionsOutput           string
	buildOptionsCore             string
	buildOptionsHelp             bool
	buildOptionsTarget           string
	buildOptionsStats            bool
	buildOptionsDebug            bool
	buildOptionsDepthQuiet       bool
	buildOptionsLlvmLinker       string
	buildOptionsLlvmTinygoTarget string
	buildOptionsLlvmStackBytes   string
	buildOptionsLlvmStackGuard   bool
	buildOptionsRecursionRefuse  bool
	buildOptionsCompile          []string
}

// buildRun runs cx build with args, the arguments after "build", and returns
// the exit code. Every failure is CXCompilationError with a message on
// stderr.
func buildRun(command *cobra.Command, args []string) int {
	options, problem := buildOptionsParse(args)
	if options.buildOptionsHelp {
		commandHelpOf(command)
		return valuetypes.CXSuccess
	}
	if problem != "" {
		return buildFail(problem + ", see cx build --help")
	}
	compileOptions, cxArgs, sourceCode, fileNames, start := runStart(options.buildOptionsCompile)
	if !start {
		return valuetypes.CXSuccess
	}
	if len(cxArgs) > 0 {
		return buildFail(fmt.Sprintf("program arguments %s are given when the built program runs, not to cx build", strings.Join(cxArgs, " ")))
	}
	if len(sourceCode) == 0 {
		return buildFail("no source files, see cx build --help")
	}
	if options.buildOptionsOutput == "" {
		output, problem := buildOutputDefault(commandLine.Args())
		if problem != "" {
			return buildFail("no output file, " + problem + ", give one with -o, see cx build --help")
		}
		if options.buildOptionsTarget == buildTargetImage {
			output = strings.TrimSuffix(output, ".exe") + buildImageExtension
		}
		options.buildOptionsOutput = output
	}
	if options.buildOptionsTarget == buildTargetLlvm {
		astbuild.AST.CxIrState.CxIrStateCompileTarget.CompileTargetExecutor = "llvm"
	}
	if !parseProgram(compileOptions, fileNames, sourceCode) {
		return valuetypes.CXCompilationError
	}
	if astbuild.AST.ProgramLibrariesUsed[opcodetable.LibraryNumberCxshell] {
		return buildFail(buildCxshellRefusal)
	}
	if options.buildOptionsTarget == buildTargetImage {
		return buildImage(options)
	}
	if options.buildOptionsTarget == buildTargetLlvm {
		return buildLlvm(options)
	}
	if astbuild.AST.ProgramLibrariesUsed[opcodetable.LibraryNumberCompiler] {
		return buildFail(buildCoreCompilerRefusal)
	}

	if missing := core.OpcodesMissingListJoin(astbuild.AST); missing != "" {
		return buildFail(fmt.Sprintf("the core has no module outside the Go standard library, and the program uses opcodes it does not include: %s", missing))
	}
	program, err := buildProgramImage()
	if err != nil {
		return buildFail(err.Error())
	}
	active := core.LibrariesActive(astbuild.AST)
	for library, used := range astbuild.AST.ProgramLibrariesUsed {
		active[library] = active[library] && used && !opcodetable.LibraryLinkedEveryCoreOf(library)
	}
	libraries := core.LibraryNames(active)
	corePath, problem := buildCorePath(options.buildOptionsCore, libraries)
	if problem != "" {
		return buildFail(problem)
	}
	if buildPathSame(corePath, options.buildOptionsOutput) {
		return buildFail(fmt.Sprintf("the output %s is the core binary", options.buildOptionsOutput))
	}
	coreBinary, err := os.ReadFile(corePath)
	if err != nil {
		return buildFileFail(sandbox.FileErrorWrap(sandbox.FileOperationRead, corePath, err))
	}
	if len(coreBinary) >= core.TrailerSize {
		if _, found, _ := core.TrailerDecode(coreBinary[len(coreBinary)-core.TrailerSize:], uint64(len(coreBinary))); found {
			return buildFail(fmt.Sprintf("%s is a built program, not a core binary", corePath))
		}
	}

	output := options.buildOptionsOutput
	if err := os.WriteFile(output, core.TrailerAppend(coreBinary, program), 0o755); err != nil {
		return buildFileFail(sandbox.FileErrorWrap(sandbox.FileOperationWrite, output, err))
	}
	// WriteFile keeps the mode of a file that exists and applies the umask.
	if err := os.Chmod(output, 0o755); err != nil {
		return buildFileFail(sandbox.FileErrorWrap(sandbox.FileOperationWrite, output, err))
	}
	return valuetypes.CXSuccess
}

// buildProgramImage keeps the enabled libraries the compiled program calls
// and returns the program as cx build appends it to the core. Its hash is
// the program hash of an execution record, see docs/ExecutionRecords.md.
func buildProgramImage() ([]byte, error) {
	core.LibrariesEnabledResolve(astbuild.AST)
	for library, enabled := range astbuild.AST.ProgramLibrariesEnabled {
		astbuild.AST.ProgramLibrariesEnabled[library] = enabled && astbuild.AST.ProgramLibrariesUsed[library]
		if !astbuild.AST.ProgramLibrariesUsed[library] {
			astbuild.AST.ProgramOperationsEnabled.OpcodeSetLibraryRemove(library)
		}
	}
	return ast.CXProgramSerialize(astbuild.AST, true, nil)
}

// buildOptionsParse splits args into the flags of cx build and the rest. It
// returns a problem with the arguments, or "".
func buildOptionsParse(args []string) (options buildOptions, problem string) {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		name, value, valueGiven := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if !strings.HasPrefix(arg, "-") {
			if arg == "help" {
				options.buildOptionsHelp = true
				continue
			}
			options.buildOptionsCompile = append(options.buildOptionsCompile, arg)
			continue
		}
		var target *string
		switch name {
		case "h", "help":
			options.buildOptionsHelp = true
			continue
		case "o", "output":
			target = &options.buildOptionsOutput
		case "core":
			target = &options.buildOptionsCore
		case "llvm-linker":
			target = &options.buildOptionsLlvmLinker
		case "llvm-tinygo-target":
			target = &options.buildOptionsLlvmTinygoTarget
		case "llvm-stack-bytes":
			target = &options.buildOptionsLlvmStackBytes
		case "target":
			target = &options.buildOptionsTarget
		case "llvm-stats":
			options.buildOptionsStats = true
			continue
		case "llvm-debug":
			options.buildOptionsDebug = true
			continue
		case "depth-quiet":
			options.buildOptionsDepthQuiet = true
			continue
		case "llvm-stack-guard":
			options.buildOptionsLlvmStackGuard = true
			continue
		case "recursion-refuse":
			options.buildOptionsRecursionRefuse = true
			continue
		default:
			options.buildOptionsCompile = append(options.buildOptionsCompile, arg)
			continue
		}
		if !valueGiven {
			if index+1 == len(args) {
				return options, fmt.Sprintf("flag %s needs a value", arg)
			}
			index++
			value = args[index]
		}
		*target = value
	}
	switch options.buildOptionsTarget {
	case "":
		options.buildOptionsTarget = buildTargetCore
	case buildTargetCore, buildTargetLlvm, buildTargetImage:
	default:
		return options, fmt.Sprintf("unknown --target %q, want %s, %s or %s", options.buildOptionsTarget, buildTargetCore, buildTargetLlvm, buildTargetImage)
	}
	if options.buildOptionsLlvmStackBytes != "" && !options.buildOptionsLlvmStackGuard {
		return options, "--llvm-stack-bytes needs --llvm-stack-guard"
	}
	if options.buildOptionsRecursionRefuse && options.buildOptionsTarget == buildTargetCore {
		return options, "--recursion-refuse needs --target=llvm or image, which build the call graph"
	}
	return options, ""
}

// buildOutputDefault names the output of cx build without -o in the working
// directory as go build does, after the first source file without .cx or
// after the one source directory, with .exe on Windows. sources are the
// arguments that sourceargs.Parse reads. It returns a problem when they
// give no single name.
func buildOutputDefault(sources []string) (string, string) {
	var files, directories []string
	skip := false
	for _, arg := range sources {
		if skip {
			skip = false
			continue
		}
		// sourceargs.Parse skips flags and the value of a flag without =.
		if len(arg) > 1 && arg[0] == '-' {
			skip = !strings.Contains(arg, "=")
			continue
		}
		if strings.HasPrefix(arg, "++") {
			continue
		}
		if pathStat, err := filelog.Stat(filepath.Clean(arg)); err == nil && pathStat.IsDir() {
			directories = append(directories, arg)
		} else {
			files = append(files, arg)
		}
	}
	var name string
	switch {
	case len(directories) == 0 && len(files) > 0:
		name = filepath.Base(files[0])
		if filepath.Ext(name) != ".cx" {
			return "", fmt.Sprintf("the source %s does not end in .cx", files[0])
		}
		name = strings.TrimSuffix(name, ".cx")
	case len(directories) == 1 && len(files) == 0:
		directory, err := filepath.Abs(directories[0])
		if err != nil {
			return "", err.Error()
		}
		name = filepath.Base(directory)
	default:
		return "", "the sources are several directories or directories and files"
	}
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "", "the sources give no name"
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if sourceStat, err := os.Stat(name); err == nil && sourceStat.IsDir() {
		return "", fmt.Sprintf("%s is a directory", name)
	}
	return name, ""
}

// buildCoreFileName returns the file name of the core that links exactly
// libraries, in number order: cx-core, then -<library> for each, so
// cx-core-file-net links file and net. make build builds every one.
func buildCoreFileName(libraries []syspackages.PackageLibraryName) corearchive.EntryFileName {
	return corearchive.FileName(libraries, corearchive.PlatformOperatingSystemName(runtime.GOOS))
}

func buildFail(message string) int {
	fmt.Fprintf(os.Stderr, "cx build: %s\n", message)
	return valuetypes.CXCompilationError
}

func buildFileFail(fileError *sandbox.FileError) int {
	return buildFail(fmt.Sprintf("%s: %s", fileError.FileErrorPath, fileError.FileErrorText))
}

// commandBuild returns cx build, which parses its own arguments in
// buildOptionsParse. Its flags are only for the help.
func commandBuild() *cobra.Command {
	command := &cobra.Command{
		Use:   buildCommand + " [cx flags] source-files [-o output] [--core path] [--target core|llvm|image]",
		Short: "Build an executable of a CX program",
		Long: `Compiles the program and writes output, one executable file that holds the
core binary, the serialized program and a trailer. The core runs the program
and passes its own command line arguments to it as os.Args. The flags of cx,
as --enable and --heap-max, may be given too.

The core has no parser. It links a system library only when the program
calls it and --enable enables it, and only the cipher library brings a
module outside the Go standard library, the cipher package of Skycoin.
The built program records the libraries it was built with, and a call
into a library that was not enabled is a runtime error. A program that uses
an opcode the core does not include is refused with the list of those
opcodes.`,
		DisableFlagParsing:    true,
		DisableFlagsInUseLine: true,
		Run:                   commandExitRun(buildRun),
	}
	helpFlags := flag.NewFlagSet(command.Name(), flag.ContinueOnError)
	helpFlags.String("output", "", "The executable `file` to write. Without -o, as go build, it is named after the first source file without .cx, or after the source directory, in the working directory, with .exe on Windows: cx build fib.cx writes fib.")
	helpFlags.String("core", "", "The core binary, or a directory of cores, the `path`. By default the core that links the libraries the program calls and --enable enables, "+buildCoreName+" for none, "+buildCoreName+"-file-net for file and net, from next to cx, then from the cores a release cx carries, then from the user cache that cx cores fills. A cx from go install needs cx cores once, see cx cores --help.")
	helpFlags.String("target", buildTargetCore, "core appends the program to a core. llvm compiles the program to LLVM IR, output.ll, and with clang (or CX_CLANG) to a native executable, output. An output ending in .ll gets the IR alone. It needs a program that runs on vm and calls no system library. image writes the image vm runs, output.cximage, for cx-core-image, the vm runner for microcontrollers. Give -stack-size to fit the board, see docs/Microcontrollers.md.")
	helpFlags.Bool("depth-quiet", false, "With --target=llvm or image, leave out the line that gives the deepest call chain and the stack a program without recursion needs. A recursive call is a warning, which stays.")
	helpFlags.Bool("recursion-refuse", false, "With --target=llvm or image, make every recursive call, direct or mutual, a compile error instead of a warning.")
	helpFlags.Bool("llvm-stats", false, "With --target=llvm, print how each scalar opcode was emitted, inline or as a call into the runtime.")
	helpFlags.Bool("llvm-debug", false, "With --target=llvm, add DWARF debug information: the source line of each instruction and the name and type of each variable kept in a register. Without it, tinygo builds with -no-debug.")
	helpFlags.String("llvm-linker", "", "With --target=llvm, clang or tinygo, the `name`. tinygo builds the executable with TinyGo, the default when there is no clang but a tinygo (or CX_TINYGO).")
	helpFlags.String("llvm-tinygo-target", "", "With --target=llvm, cross compile for this TinyGo target `name`, such as pico, with tinygo.")
	helpFlags.Bool("llvm-stack-guard", false, "With --target=llvm, make each function in or reaching a cycle of calls check the native stack pointer at entry, so runaway recursion stops with the vm stack overflow line and exit code 6. Off by default: recursion compiles like C and the stack limit of the host stops a runaway. See docs/LlvmTarget.md.")
	helpFlags.String("llvm-stack-bytes", "", "With --llvm-stack-guard, the native stack in bytes, `n`, that a recursive program may use before it stops with a stack overflow. By default 7/8 of the stack of the main thread.")
	helpFlags.Bool("help", false, "Print this help")
	command.Flags().AddFlagSet(commandFlagsFromGo(helpFlags, map[string]string{"output": "o", "help": "h"}))
	return command
}

// buildCoreCompilerRefusal is why cx build makes no executable of a program
// that calls sys/compiler: it runs the Go compiler of cx, which no core
// links (decision D152).
const buildCoreCompilerRefusal = "the program uses the compiler library, which no cx build core links, run it with cx"

// buildCxshellRefusal is why cx build makes no executable, image or native
// program that calls sys/cxshell: no core links the shell (decision D172).
const buildCxshellRefusal = "the program uses the cxshell library, which no cx build core links, run it with cx"
