package embedding

import (
	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	output "github.com/skycoin/skycoin-cx/t0-cx-core-output"
	opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	ir "github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	astbuild "github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	compileropcodes "github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	printer "github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
	"github.com/skycoin/skycoin-cx/t6-cx-command-programrun"
	parsing "github.com/skycoin/skycoin-cx/t6-cx-compiler-parsing"
)

// Compiler is the Go compiler of sys/compiler (decision D152), which
// LibrariesPrepare installs. It compiles a program as cx does, into a fresh
// program of its own, and keeps the compiler state of the program that runs.
type Compiler struct{}

// CompilerSourcesParse compiles sources named by names as cx compiles the
// files of its command line, with the operations and output mode of the
// program that runs.
func (Compiler) CompilerSourcesParse(names [][]byte, sources [][]byte, operations *opcodetable.OpcodeSet, mode output.Mode) (parse compileropcodes.CompilerParse) {
	saved := compilerStateSave()
	defer saved.compilerStateRestore()
	// The compiled program is a run of its own, so its failed check is an error
	// for the program that compiles it.
	defer assert.RunInvariantCatch(func(failure *assert.RunInvariantFailure) {
		parse = compileropcodes.CompilerParse{CompilerParseErrors: []compileropcodes.CompilerError{{CompilerErrorText: []byte("error: " + failure.Error())}}}
	})
	prgrm := ProgramNew()
	if saved.compilerStateProgram != nil {
		prgrm.ProgramSourcePath = saved.compilerStateProgram.ProgramSourcePath
		prgrm.ProgramDebugGoStack = saved.compilerStateProgram.ProgramDebugGoStack
	}
	builtinPackages := len(prgrm.CXPackages)
	prgrm.ProgramOperationsEnabled = *operations
	prgrm.ProgramExtensionLibrariesCopy()
	prgrm.ProgramOutputMode = mode
	CompilerStateReset(prgrm)
	fileNames := make([]ast.CXSourceFilePathText, len(names))
	texts := make([]string, len(sources))
	for i := range names {
		fileNames[i], texts[i] = ast.CXSourceFilePathText(names[i]), string(sources[i])
	}
	err := parsing.SourceStringsParseQuiet(texts, fileNames)
	prgrm = astbuild.AST
	syntax := SyntaxErrorsReported(prgrm, err)
	if !syntax {
		if _, missing := prgrm.FunctionGet(prgrm.CxIrState.CxIrStateNameMain, prgrm.CxIrState.CxIrStateNameMain); missing != nil {
			MainPackageAdd(prgrm)
		}
		if err := parsing.SysInitFunctionAdd(prgrm); err != nil {
			parse.CompilerParseErrors = append(parse.CompilerParseErrors, compileropcodes.CompilerError{CompilerErrorText: []byte("error: initializing *init: " + err.Error())})
		}
		astbuild.LineNo = 0
	}
	lines, errorTexts := printer.CompileErrorsCollect(prgrm)
	for i, text := range errorTexts {
		parse.CompilerParseErrors = append(parse.CompilerParseErrors, compileropcodes.CompilerError{CompilerErrorLine: int32(lines[i]), CompilerErrorText: text})
	}
	if syntax {
		if len(parse.CompilerParseErrors) == 0 {
			parse.CompilerParseErrors = append(parse.CompilerParseErrors, compileropcodes.CompilerError{CompilerErrorText: []byte("error: " + err.Error())})
		}
		return parse
	}
	if prgrm.CxIrState.CompileErrorList.CompileErrorListFailed && len(parse.CompilerParseErrors) == 0 {
		parse.CompilerParseErrors = append(parse.CompilerParseErrors, compileropcodes.CompilerError{CompilerErrorText: []byte("error: " + parsing.ErrCompilation.Error())})
	}
	parse.CompilerParseProgram = prgrm
	compilerPackagesRead(prgrm, builtinPackages, &parse)
	return parse
}

// CompilerProgramLower lowers prgrm to the image cx build --target=image
// writes, byte for byte.
func (Compiler) CompilerProgramLower(prgrm *ast.CXProgram) (imageFile []byte, errorText []byte) {
	saved := compilerStateSave()
	defer saved.compilerStateRestore()
	// The compiled program is a run of its own, so its failed check is an error
	// for the program that compiles it.
	defer assert.RunInvariantCatch(func(failure *assert.RunInvariantFailure) {
		imageFile, errorText = nil, []byte("error: "+failure.Error())
	})
	image, problem, _ := programrun.ExecutorImageBuild(prgrm)
	if problem != "" {
		return nil, []byte("error: " + problem)
	}
	return ir.ImageFileEncode(&image), nil
}
