package cx

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
	filelog "github.com/skycoin/skycoin-cx/t0-cx-runtime-filelog"

	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t1-cx-runtime-profiling"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	printer "github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
	"github.com/skycoin/skycoin-cx/t5-cx-compiler-fullparsing" // thin: only Tokenize; no depth gain
	"github.com/skycoin/skycoin-cx/t6-cx-compiler-parsing"     // thin: only AddInitFunction, ErrCompilation, ParseSourceStrings; no depth gain
	"github.com/skycoin/skycoin-cx/t6-cx-library-registry"     // thin: only MakeProgram, RegisterPackages; no depth gain
	"github.com/skycoin/skycoin-cx/t7-cx-command-embedding"
	"github.com/skycoin/skycoin-cx/t7-cx-tools-repl" // thin: only Repl, TargetFunctionName, SessionSourceFilesSet; only user of cxrepl, could merge it here
)

// parseProgram compiles the source files as parseProgramCode does and ends
// the process when they do not compile.
func parseProgram(options cxCmdFlags, fileNames []ast.CXSourceFilePathText, sourceCode []*os.File) bool {
	run, code := parseProgramCode(options, fileNames, sourceCode, nil)
	if !run {
		profiling.CleanupAndExit(code)
	}
	return run
}

// parseProgramCode compiles the source files into astbuild.AST. It reports
// false with the exit code when they do not compile. host is nil for the cx
// command.
func parseProgramCode(options cxCmdFlags, fileNames []ast.CXSourceFilePathText, sourceCode []*os.File, host *ProgramRunOptions) (run bool, code int) {
	stderr := programRunStderrWriterOf(host)
	stopCPUProfile, err := profiling.CPUProfileStart("parse", profiling.DebugProfileRate)
	if err != nil {
		fmt.Fprintln(stderr, err)
		stopCPUProfile = func() error { return nil }
	}
	defer func() {
		if err := stopCPUProfile(); err != nil {
			fmt.Fprintln(stderr, err)
		}
	}()

	if profiling.DebugProfile {
		defer func() {
			if err := profiling.DumpMemProfile("parse"); err != nil {
				fmt.Fprintln(stderr, err)
			}
		}()
	}

	profiling.ProfileStart("parse")
	defer profiling.ProfileStop("parse")
	defer func() { printer.CompileErrorsPrint(astbuild.AST) }()

	if astbuild.AST == nil {
		// OBJMODEL: state.CXProgramMng.CXProgramAlloc(), phase 4 #371.
		// Also state.CXProgramMng.CXProgramRelease(gid), phase 4 #371. Site S0056 S0057.
		astbuild.AST = registry.ProgramMake()
		registry.PackagesRegister(astbuild.AST)
	}

	sources := make([]string, len(sourceCode))
	for i, file := range sourceCode {
		source, err := io.ReadAll(file)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return false, valuetypes.CXCompilationError
		}
		sources[i] = string(source)
	}

	// Setting what function to start in if using the REPL.
	repl.TargetFunctionName = opcodetable.MainFunction
	repl.SessionSourceFilesSet(fileNames, sources)

	if err := compileSourceStrings(fileNames, sources); err != nil {
		if err != parsing.ErrCompilation {
			fmt.Fprintln(programRunStdoutWriterOf(host), "error:", err)
		}
		return false, valuetypes.CXCompilationError
	}

	return true, valuetypes.CXSuccess
}

// sourceFilesCompileNames returns the name the compiler gives each source
// file, its host path as the command line or a directory listing gave it.
func sourceFilesCompileNames(sourceFiles []hostpath.SourceFile) []ast.CXSourceFilePathText {
	fileNames := make([]ast.CXSourceFilePathText, len(sourceFiles))
	for index, sourceFile := range sourceFiles {
		fileNames[index] = ast.CXSourceFilePathText(sourceFile.Text())
	}
	return fileNames
}

// compileSourceStrings compiles sources, named by fileNames, into actions.AST
// with its *init. The cx command and the tests compile through it (#516).
func compileSourceStrings(fileNames []ast.CXSourceFilePathText, sources []string) error {
	embedding.CompilerStateReset(astbuild.AST)
	// The compile errors print on return, and before a panic of the compiler.
	defer func() { printer.CompileErrorsPrint(astbuild.AST) }()
	parseError := parsing.SourceStringsParseQuiet(sources, fileNames)
	if embedding.SyntaxErrorsReported(astbuild.AST, parseError) {
		return parseError
	}

	// Checking if a main package exists. If not, create and add it to `AST`.
	if _, err := astbuild.AST.FunctionGet(astbuild.AST.CxIrState.CxIrStateNameMain, astbuild.AST.CxIrState.CxIrStateNameMain); err != nil {
		embedding.MainPackageAdd(astbuild.AST)
	}

	// *init initializes the globals. It compiles after errors in the function
	// bodies too, to report the errors of the global initializers.
	if err := parsing.SysInitFunctionAdd(astbuild.AST); err != nil && parseError == nil {
		return fmt.Errorf("initializing *init: %w", err)
	}

	astbuild.LineNo = 0

	if parseError != nil || astbuild.AST.CxIrState.CompileErrorList.CompileErrorListFailed {
		return parsing.ErrCompilation
	}
	return nil
}

// optionTokenize checks if the user wants to use CX to generate the lexer tokens
func printTokenize(options cxCmdFlags, sourceFiles []hostpath.SourceFile, stdout io.Writer) {
	var r *os.File
	w := stdout
	var err error
	var lines []string
	var sourceFilePathText ast.CXSourceFilePathText

	if len(sourceFiles) == 0 {
		r = os.Stdin
	} else {
		sourceFile := sourceFiles[0]
		sourceFilePathText = ast.CXSourceFilePathText(sourceFile.Text())
		if len(sourceFiles) > 1 {
			fmt.Fprintln(os.Stderr, "Multiple source files detected. Ignoring all except", sourceFilePathText)
		}
		r, err = filelog.Open(sourceFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ProgramError reading:", sourceFilePathText, err)
			return
		}
		defer r.Close()

		bytesRead, err := os.ReadFile(sourceFile.Text())
		if err != nil {
			fmt.Fprintln(os.Stderr, "ProgramError reading:", sourceFilePathText, err)
			return
		}

		file_content := string(bytesRead)
		lines = strings.Split(file_content, "\n")
	}

	if options.lexerOutput != "" {
		tokenPath, err := hostpath.PathNew(options.lexerOutput)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ProgramError writing:", options.lexerOutput, err)
			return
		}
		tokenFile, err := filelog.Create(tokenPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ProgramError writing:", options.lexerOutput, err)
			return
		}
		defer tokenFile.Close()
		w = tokenFile
	}

	fullparsing.Tokenize(r, w, lines, sourceFilePathText)
}

// printProgramAST prints the program, or starts the REPL without source
// files, and returns the exit code.
func printProgramAST(options cxCmdFlags, cxArgs []string, sourceCode []*os.File) int {
	profiling.ProfileStart("run")
	defer profiling.ProfileStop("run")

	if options.replMode || len(sourceCode) == 0 {
		repl.Repl()
		return valuetypes.CXSuccess
	}

	// Print CX program.
	astbuild.AST.ProgramPrint()

	if astbuild.AST.ProgramAssertFailed {
		return valuetypes.CXAssert
	}
	return valuetypes.CXSuccess
}

// WorkspaceSourceDirectory is the src directory of the workspace that imports
// resolve under, from --cxpath, else CXPATH, else cx/ in the home directory.
// It returns an error when none is known, as on js/wasm without HOME.
func WorkspaceSourceDirectory(options cxCmdFlags) (hostpath.Path, error) {
	workspaceRoot, err := hostpath.WorkspaceRootResolve(options.cxpath, os.Getenv("CXPATH"), cxPathHomeDirectory)
	if err != nil {
		return hostpath.Path{}, err
	}
	return workspaceRoot.SourceDirectoryJoin()
}

// cxPathHomeDirectory is the home directory of the user, $HOME on Unix and
// %USERPROFILE% on Windows. os/user would need cgo for the same answer.
var cxPathHomeDirectory = os.UserHomeDir
