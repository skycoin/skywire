package embedding

import (
	"bytes"
	"slices"

	output "github.com/skycoin/skycoin-cx/t0-cx-runtime-output"
	opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	ir "github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	astbuild "github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	compileropcodes "github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	printer "github.com/skycoin/skycoin-cx/t4-cx-runtime-printer"
	core "github.com/skycoin/skycoin-cx/t5-cx-runtime-core"
	parsing "github.com/skycoin/skycoin-cx/t9-cx-compiler-parsing"
)

// Compiler is the Go compiler of sys/compiler (decision D152), which
// LibrariesPrepare installs. It compiles a program as cx does, into a fresh
// program of its own, and keeps the compiler state of the program that runs.
type Compiler struct{}

// compilerState is the package state the Go compiler reads and writes,
// saved around a compile of the compiler library.
type compilerState struct {
	compilerStateProgram     *ast.CXProgram
	compilerStateFile        ast.SourceFileGid
	compilerStateLine        int
	compilerStateLineText    ast.CXSourceLineText
	compilerStateTemporaries int
}

func compilerStateSave() compilerState {
	return compilerState{astbuild.AST, astbuild.CurrentFile, astbuild.LineNo, astbuild.LineText, astbuild.TemporaryVariableCounter}
}

func (state compilerState) compilerStateRestore() {
	astbuild.AST, astbuild.CurrentFile, astbuild.LineNo, astbuild.LineText = state.compilerStateProgram, state.compilerStateFile, state.compilerStateLine, state.compilerStateLineText
	astbuild.TemporaryVariableCounter = state.compilerStateTemporaries
}

// CompilerSourcesParse compiles sources named by names as cx compiles the
// files of its command line, with the operations and output mode of the
// program that runs.
func (Compiler) CompilerSourcesParse(names [][]byte, sources [][]byte, operations *opcodetable.OpcodeSet, mode output.Mode) compileropcodes.CompilerParse {
	saved := compilerStateSave()
	defer saved.compilerStateRestore()
	prgrm := ProgramNew()
	if saved.compilerStateProgram != nil {
		prgrm.ProgramSourcePath = saved.compilerStateProgram.ProgramSourcePath
		prgrm.ProgramDebugGoStack = saved.compilerStateProgram.ProgramDebugGoStack
	}
	builtinPackages := len(prgrm.CXPackages)
	prgrm.ProgramOperationsEnabled = *operations
	prgrm.ProgramOutputMode = mode
	CompilerStateReset(prgrm)
	fileNames := make([]ast.CXSourceFilePathText, len(names))
	texts := make([]string, len(sources))
	for i := range names {
		fileNames[i], texts[i] = ast.CXSourceFilePathText(names[i]), string(sources[i])
	}
	err := parsing.SourceStringsParseQuiet(texts, fileNames)
	prgrm = astbuild.AST
	syntax := err != nil && len(prgrm.CxIrState.CompileErrorList.CompileErrorListRecords) == 0
	for _, record := range prgrm.CxIrState.CompileErrorList.CompileErrorListRecords {
		syntax = syntax || record.CompileErrorRecordCode == ast.CompileErrorCodeSyntax || record.CompileErrorRecordCode == ast.CompileErrorCodeNoPackageDefined
	}
	var parse compileropcodes.CompilerParse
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

// compilerPackagesRead gives parse the packages prgrm declares after its
// first builtinPackages, their functions and structs in name order without
// methods and *init, and the type table of their declarations when the
// program has no errors.
func compilerPackagesRead(prgrm *ast.CXProgram, builtinPackages int, parse *compileropcodes.CompilerParse) {
	var structs []*ast.CXStruct
	var functions []*ast.CXFunction
	for index := builtinPackages; index < len(prgrm.CXPackages); index++ {
		pkg := &prgrm.CXPackages[index]
		read := compileropcodes.CompilerPackage{CompilerPackageName: []byte(prgrm.CXProgramNameText(pkg.NameGid))}
		functionNames := make([]ast.CXNameText, 0, len(pkg.Functions))
		functionsByName := map[ast.CXNameText]*ast.CXFunction{}
		for functionNameGid, gid := range pkg.Functions {
			text := prgrm.CXProgramNameText(functionNameGid)
			fn := prgrm.CxIrState.CxIrStateFunctionGetOrNil(gid)
			if fn == nil || bytes.IndexByte(prgrm.CXProgramNameBytes(functionNameGid), '.') >= 0 || text != "" && text[0] == '*' {
				continue
			}
			functionNames = append(functionNames, text)
			functionsByName[text] = fn
		}
		slices.Sort(functionNames)
		for _, functionName := range functionNames {
			read.CompilerPackageFunctions = append(read.CompilerPackageFunctions, int32(len(functions)))
			functions = append(functions, functionsByName[functionName])
		}
		structNames := make([]ast.CXNameText, 0, len(pkg.Structs))
		structsByName := map[ast.CXNameText]*ast.CXStruct{}
		for structNameGid, structIndex := range pkg.Structs {
			text := prgrm.CXProgramNameText(structNameGid)
			structNames = append(structNames, text)
			structsByName[text] = &prgrm.CXStructs[structIndex]
		}
		slices.Sort(structNames)
		for _, structName := range structNames {
			read.CompilerPackageStructs = append(read.CompilerPackageStructs, int32(len(structs)))
			structs = append(structs, structsByName[structName])
		}
		if pkg.Globals != nil {
			for _, field := range pkg.Globals.Fields {
				read.CompilerPackageGlobals = append(read.CompilerPackageGlobals, []byte(prgrm.CXProgramNameText(prgrm.CXTypeSignatureFromArrayGet(field).NameGid)))
			}
		}
		parse.CompilerParsePackages = append(parse.CompilerParsePackages, read)
	}
	if len(parse.CompilerParseErrors) > 0 {
		return
	}
	table, structTypes, functionRecords := ast.ReflectTableDeclarationsBuild(prgrm, structs, functions)
	for i := range parse.CompilerParsePackages {
		read := &parse.CompilerParsePackages[i]
		for j, ordinal := range read.CompilerPackageStructs {
			read.CompilerPackageStructs[j] = structTypes[ordinal]
		}
		for j, ordinal := range read.CompilerPackageFunctions {
			read.CompilerPackageFunctions[j] = functionRecords[ordinal]
		}
	}
	parse.CompilerParseTypes = table
}

// CompilerProgramLower lowers prgrm to the image cx build --target=image
// writes, byte for byte.
func (Compiler) CompilerProgramLower(prgrm *ast.CXProgram) ([]byte, []byte) {
	saved := compilerStateSave()
	defer saved.compilerStateRestore()
	image, problem, _ := core.ExecutorImageBuild(prgrm)
	if problem != "" {
		return nil, []byte("error: " + problem)
	}
	return ir.ImageFileEncode(&image), nil
}
