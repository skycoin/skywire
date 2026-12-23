package cxtcell

import (
	"sync"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-extension"
)

// LibraryName is the name --enable takes. The library reaches the terminal,
// so a program calls it only under --enable=tcell.
const LibraryName = "tcell"

// programScreens holds the screen of each program that opened one, until its
// run ends. programScreensLock guards the map, as programs run at once.
var (
	programScreensLock sync.RWMutex
	programScreens     = map[*ast.CXProgram]*ProgramScreen{}
)

// Library returns the tcell library for extension.LibraryRegister. The
// functions have no vm form, and vm runs them through their handlers. Each
// program has its own screen, so programs that draw run at the same time in
// one process.
func Library() extension.Library {
	return extension.Library{
		LibraryName:               LibraryName,
		LibraryProgramsConcurrent: true,
		LibraryProgramRunEnd:      programScreenEnd,
		LibraryFunctions: []extension.Function{
			{FunctionName: "tcell.ScreenOpen", FunctionOutputs: "bool str", FunctionRun: opScreenOpen},
			{FunctionName: "tcell.ScreenOpenSimulated", FunctionInputs: "i32 i32", FunctionOutputs: "bool str", FunctionRun: opScreenOpenSimulated},
			{FunctionName: "tcell.ScreenClose", FunctionRun: screenHandler((*ProgramScreen).ScreenClose)},
			{FunctionName: "tcell.ScreenSizeGet", FunctionOutputs: "i32 i32", FunctionRun: opScreenSizeGet},
			{FunctionName: "tcell.ScreenClear", FunctionRun: screenHandler((*ProgramScreen).ScreenClear)},
			{FunctionName: "tcell.ScreenShow", FunctionRun: screenHandler((*ProgramScreen).ScreenShow)},
			{FunctionName: "tcell.ScreenRedraw", FunctionRun: screenHandler((*ProgramScreen).ScreenRedraw)},
			{FunctionName: "tcell.CursorHide", FunctionRun: screenHandler((*ProgramScreen).CursorHide)},
			{FunctionName: "tcell.CellSet", FunctionInputs: "i32 i32 str i32 i32 i32", FunctionRun: opCellSet},
			{FunctionName: "tcell.CellGet", FunctionInputs: "i32 i32", FunctionOutputs: "str i32 i32 i32", FunctionRun: opCellGet},
			{FunctionName: "tcell.TextSet", FunctionInputs: "i32 i32 str i32 i32 i32", FunctionRun: opTextSet},
			{FunctionName: "tcell.EventRead", FunctionInputs: "i32", FunctionOutputs: "i32 i32 i32 i32 i32 i32", FunctionRun: opEventRead},
			{FunctionName: "tcell.EventKeyPost", FunctionInputs: "i32 i32 i32", FunctionRun: opEventKeyPost},
		},
	}
}

// programScreenOf returns the screen of prgrm, nil before it opened one.
func programScreenOf(prgrm *ast.CXProgram) *ProgramScreen {
	programScreensLock.RLock()
	defer programScreensLock.RUnlock()
	return programScreens[prgrm]
}

// programScreenMake returns the screen of prgrm to open.
func programScreenMake(prgrm *ast.CXProgram) *ProgramScreen {
	programScreensLock.Lock()
	defer programScreensLock.Unlock()
	programScreen, found := programScreens[prgrm]
	if !found {
		programScreen = &ProgramScreen{screenStopRequested: &prgrm.ProgramStopRequested}
		programScreens[prgrm] = programScreen
	}
	return programScreen
}

// programScreenEnd closes the screen prgrm left open when its run ends.
func programScreenEnd(prgrm *ast.CXProgram) {
	programScreenOf(prgrm).ScreenClose()
	programScreensLock.Lock()
	defer programScreensLock.Unlock()
	delete(programScreens, prgrm)
}

// screenHandler is the handler of a function of the screen without values.
func screenHandler(screenFunction func(programScreen *ProgramScreen)) ast.OpcodeGoFunction {
	return func(prgrm *ast.CXProgram, _ []ast.CXValue, _ []ast.CXValue) {
		screenFunction(programScreenOf(prgrm))
	}
}

func opScreenOpen(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
	opened, problem := programScreenMake(prgrm).ScreenOpen(prgrm.ProgramTerminal.ScreenHost())
	outputs[0].BoolSet(prgrm, opened)
	outputs[1].StrBytesSet(prgrm, []byte(problem))
}

func opScreenOpenSimulated(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	opened, problem := programScreenMake(prgrm).ScreenOpenSimulated(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm))
	outputs[0].BoolSet(prgrm, opened)
	outputs[1].StrBytesSet(prgrm, []byte(problem))
}

func opScreenSizeGet(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
	columns, rows := programScreenOf(prgrm).ScreenSizeGet()
	outputs[0].I32Set(prgrm, columns)
	outputs[1].I32Set(prgrm, rows)
}

func opCellSet(prgrm *ast.CXProgram, inputs []ast.CXValue, _ []ast.CXValue) {
	programScreenOf(prgrm).CellSet(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), string(inputs[2].StrBytesGet(prgrm)), inputs[3].I32Get(prgrm), inputs[4].I32Get(prgrm), inputs[5].I32Get(prgrm))
}

func opCellGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	text, foreground, background, attributes := programScreenOf(prgrm).CellGet(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm))
	outputs[0].StrBytesSet(prgrm, []byte(text))
	outputs[1].I32Set(prgrm, foreground)
	outputs[2].I32Set(prgrm, background)
	outputs[3].I32Set(prgrm, attributes)
}

func opTextSet(prgrm *ast.CXProgram, inputs []ast.CXValue, _ []ast.CXValue) {
	programScreenOf(prgrm).TextSet(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), string(inputs[2].StrBytesGet(prgrm)), inputs[3].I32Get(prgrm), inputs[4].I32Get(prgrm), inputs[5].I32Get(prgrm))
}

func opEventRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	kind, key, character, modifiers, columns, rows := programScreenOf(prgrm).EventRead(inputs[0].I32Get(prgrm))
	for index, value := range [...]int32{kind, key, character, modifiers, columns, rows} {
		outputs[index].I32Set(prgrm, value)
	}
}

func opEventKeyPost(prgrm *ast.CXProgram, inputs []ast.CXValue, _ []ast.CXValue) {
	programScreenOf(prgrm).EventKeyPost(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm))
}
