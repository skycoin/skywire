// Package lower turns a compiled CXProgram into an ir.Image, steps 4 and 6
// of skycoin/skycoin-cx#408. It lowers integer, float and bool operators,
// conversions, print, string.PrintLine, printf with a literal format,
// identity, declarations, jumps, test and calls to other functions. An
// operand may index arrays, select struct fields and dereference pointers
// into the stack, the data segment and the heap, and index slices, as
// FinalOffsetGet does. append, len and escaped locals use the heap of vm. A
// function using anything else is reported as a Failure
// with a reason code, and its ir.Func gets no code.
package lower

import (
	"fmt"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	"github.com/skycoin/skycoin-cx/t0-cx-core-output"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. Lowering reads them and emits
	// the vm heap opcodes, whose collector the host runs, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// ReasonNames names each ReasonCode for reports. Read only.
var ReasonNames = [ReasonCount]FailureReasonText{
	ReasonNone:                         "none",
	ReasonOpcodeOutsideSubset:          "opcode outside subset",
	ReasonOperandNotScalar:             "operand not scalar",
	ReasonOperandIndexed:               "operand indexed",
	ReasonOperandOutsideData:           "operand outside data",
	ReasonOperandByReference:           "operand by reference",
	ReasonOperandCount:                 "operand count",
	ReasonDeclarationType:              "declaration type",
	ReasonExpressionType:               "expression type",
	ReasonCalleeLayout:                 "callee layout",
	ReasonParameterLayout:              "parameter layout",
	ReasonOperandHeap:                  "operand heap",
	ReasonPrintfFormat:                 "printf format",
	ReasonOperandOutsideFrame:          "operand outside frame",
	ReasonLibraryFunctionOutsideSubset: "library function outside subset",
	ReasonOperationRefused:             "operation not enabled",
	ReasonFunctionValueCallImage:       "function value call in an image",
}

// Program lowers every function of prgrm that is not a built-in. Functions
// that do not lower are listed in the failures and have no code. prgrm must
// be compiled and not yet run. A program that uses the heap is lowered a
// second time with the scratch after a heap of the heap cap.
func Program(prgrm *ast.CXProgram) (ir.Image, []Failure) {
	return programLowerWithHeapCap(prgrm, false)
}

// ProgramWithOldLoopOperators is Program for a run in this process, where a
// vm can reach prgrm. A file, graphics, random or clock operator, or a
// registered function, without a vm form lowers to OpcodeOldLoopOperatorRun,
// which runs it on the handler of the old loop, so such a call no longer keeps
// its function off vm.
// An image file, cxir and --target=llvm use Program.
func ProgramWithOldLoopOperators(prgrm *ast.CXProgram) (ir.Image, []Failure) {
	return programLowerWithHeapCap(prgrm, true)
}

// programLowerWithHeapCap is Program, with old loop operators when
// oldLoopOperatorsAllowed. A program that uses the heap is lowered again
// with the heap cap.
func programLowerWithHeapCap(prgrm *ast.CXProgram, oldLoopOperatorsAllowed bool) (ir.Image, []Failure) {
	if code := prgrm.CXProgramOperationRefused(); code != 0 {
		return ir.Image{}, []Failure{{FailureReason: ReasonOperationRefused, FailureOpcode: uint32(code)}}
	}
	image, failures, heapFunction := programLower(prgrm, 0, oldLoopOperatorsAllowed)
	if heapFunction >= 0 {
		heapCap := pointerToUint32(prgrm, min(ast.HeapCap(prgrm), opcodetable.EscapeOffsetFlag/2))
		image, failures, _ = programLower(prgrm, heapCap, oldLoopOperatorsAllowed)
		image.ImageHeapSizeBytes = heapCap
		image.ImageHeapSizeInit = pointerToUint32(prgrm, min(prgrm.ProgramHeapInitialSizeOf(), opcodetable.EscapeOffsetFlag/2))
	}
	return image, failures
}

// programLower is Program with the scratch heapSizeBytes bytes after the data
// segment. It returns the first function that uses the heap, or -1.
func programLower(prgrm *ast.CXProgram, heapSizeBytes uint32, oldLoopOperatorsAllowed bool) (ir.Image, []Failure, int) {
	s := &state{
		stateProgram:                 prgrm,
		stateOldLoopOperatorsAllowed: oldLoopOperatorsAllowed,
		stateHeapSizeBytes:           heapSizeBytes,
		stateStackSizeBytes:          pointerToUint32(prgrm, prgrm.Stack.SizeBytes),
		stateDataStart:               pointerToUint32(prgrm, prgrm.Data.StartsAt),
		stateFiles:                   map[ast.SourceFileGid]uint32{},
		stateLocalNames:              map[ir.ImageNameText]uint32{},
	}
	s.stateDataEnd = s.stateDataStart + pointerToUint32(prgrm, prgrm.Data.SizeBytes)
	opcodeTableBuild(&s.stateTable)
	s.statePrintfCode = opcodeNumber("printf")
	s.statePrintLineCode = opcodeNumber("string.PrintLine")
	s.stateLengthCode = opcodeNumber("len")
	s.stateTimeSleepCode = opcodeNumber("time.Sleep")
	s.stateSprintfCode = opcodeNumber("sprintf")
	s.stateStrConcatenationCode = opcodeNumber("string.Concatenation")
	s.stateStrSubstringCode = opcodeNumber("string.SubstringByByteRange")
	s.stateBytesOfStringCode = opcodeNumber("string.BytesOfString")
	s.stateI32StrCode = opcodeNumber("i32.str")
	s.stateI64StrCode = opcodeNumber("i64.str")
	if row, found := opcodetable.LibraryFunctionLiveByName(opcodetable.LibraryCodeOsproc, "osproc.Run"); found {
		s.stateOsprocRunCode = row.FunctionCode
	}

	image := &s.stateImage
	image.ImageStackSizeBytes = s.stateStackSizeBytes
	image.ImageDataStart = s.stateDataStart
	image.ImageData = append([]byte(nil), prgrm.Memory[s.stateDataStart:s.stateDataEnd]...)
	if ast.ReflectTableUsed(prgrm) {
		s.reflectTablePlace()
	}
	functions := prgrm.CXProgramFunctionSlotCount()
	image.ImageFuncs = make([]ir.Func, functions)
	image.ImageFuncNames = make([]ir.ImageNameText, functions)
	image.ImageEntryInit = ir.ImageFuncNone
	image.ImageEntryMain = ir.ImageFuncNone

	image.ImageOperationsEnabled = prgrm.ProgramOperationsEnabled
	image.ImageOutputMode = prgrm.ProgramOutputMode
	s.stateHandOff = prgrm.ProgramOutputMode != output.ModeBatch

	if packageIndex, found := prgrm.Packages[prgrm.CxIrState.CxIrStateNameMain]; found {
		mainPackage, err := prgrm.PackageFromArrayGet(packageIndex)
		assert.RunInvariantTrue(&prgrm.CxIrState.CxIrStateRunInvariant, err == nil, "lower: main package index out of range")
		if functionIndex, found := mainPackage.Functions[prgrm.CxIrState.CxIrStateNameSysInit]; found {
			image.ImageEntryInit = ast.CXFunctionGidSlot(functionIndex)
		}
		if functionIndex, found := mainPackage.Functions[prgrm.CxIrState.CxIrStateNameMain]; found {
			image.ImageEntryMain = ast.CXFunctionGidSlot(functionIndex)
		}
	}

	heapFunction := -1
	var failures []Failure
	for functionIndex := 0; functionIndex < functions; functionIndex++ {
		fn := prgrm.CXProgramFunctionSlotLive(functionIndex)
		if fn == nil {
			continue
		}
		image.ImageFuncNames[functionIndex] = ir.ImageNameText(prgrm.CXProgramNameText(fn.NameGid))
		if fn.BuiltIn() {
			continue
		}
		if failure, failed := s.function(uint32(functionIndex), fn); failed {
			failures = append(failures, failure)
		}
		if s.stateHeapUsed && heapFunction < 0 {
			heapFunction = functionIndex
		}
	}
	s.readOnlyEnd()
	return s.stateImage, failures, heapFunction
}

// opcodeNumber returns the language number of a live opcode name.
func opcodeNumber(builtinName opcodetable.CXBuiltinName) int {
	row, found := opcodetable.OpcodeLifecycleLiveByName(builtinName)
	assert.SharedInvariantTrue(found, "lower: opcode "+assert.ViolationText(builtinName)+" is not live")
	return row.Code
}

// jumpTarget clamps a target expression to lineCount, where the old loop
// returns. A negative target would index out of range in the old loop.
func jumpTarget(prgrm *ast.CXProgram, target int, lineCount int) int {
	assert.RunInvariantTrue(&prgrm.CxIrState.CxIrStateRunInvariant, target >= 0, assert.ViolationText(fmt.Sprintf("lower: jump to expression %d", target)))
	if target > lineCount {
		return lineCount
	}
	return target
}

// machinePointerSizeBytes is the size of a pointer in memory.
const machinePointerSizeBytes = uint32(valuetypes.PointerSizeBytes)

// writeEnd adds the store of writeBegin, if any.
func writeEnd(code []ir.Instr, store pendingStore) []ir.Instr {
	if !store.pendingStoreActive {
		return code
	}
	return append(code, store.pendingStoreInstr)
}

// pointerToUint32 narrows an offset or size. An image addresses 4 GB.
func pointerToUint32(prgrm *ast.CXProgram, pointer valuetypes.Pointer) uint32 {
	assert.RunInvariantTrue(&prgrm.CxIrState.CxIrStateRunInvariant, uint64(pointer) <= uint64(^uint32(0)), "lower: offset does not fit in 32 bits")
	return uint32(pointer)
}

// libraryBufferInput reports whether a library function input is a byte
// buffer, an input of undefined type. The caller passes a ui8 array, which
// the function reads or fills in place, see docs/Networking.md.
func libraryBufferInput(prgrm *ast.CXProgram, signatureIndex ast.CXTypeSignatureIndex) bool {
	signature := prgrm.CXTypeSignatureFromArrayGet(signatureIndex)
	switch signature.Type {
	case ast.TypeAtomic:
		return valuetypes.Code(signature.Meta) == valuetypes.UNDEFINED
	case ast.TypeCXArgumentDeprecate:
		return prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(signature.Meta)).Type == valuetypes.UNDEFINED
	}
	return false
}

// libraryOpcodeOf returns the image opcode of a system library opcode that
// runs on vm, ir.OpcodeInvalid for any other opcode (decision D119).
func libraryOpcodeOf(opcode int) ir.Opcode {
	return ir.OpcodeOfLibraryOperation(opcode)
}

// OsArgsAddress returns the address of the global os.Args, which osArgsWrite
// fills before main runs on the old loop and vm.ArgumentsWrite on vm, or 0
// when os is not imported.
func OsArgsAddress(prgrm *ast.CXProgram) uint32 {
	packageIndex, imported := prgrm.Packages[prgrm.CxIrState.CxIrStateNameOs]
	if !imported {
		return 0
	}
	osPackage, err := prgrm.PackageFromArrayGet(packageIndex)
	if err != nil {
		return 0
	}
	global, err := osPackage.GlobalGet(prgrm, prgrm.CxIrState.CxIrStateNameOsArgs)
	if err != nil {
		return 0
	}
	return pointerToUint32(prgrm, global.OffsetGet(prgrm))
}
