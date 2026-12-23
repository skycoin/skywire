//go:build !nocxos

package fileopcodes

import (
	"encoding/binary"
	"math"
	"os"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-library-filetable"
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

const (
	OsSeekSet = iota
	OsSeekCurrent
	OsSeekEnd
)

// ValidFile returns the open file of the handle resource of prgrm, nil for one that is not open.
func ValidFile(prgrm *ast.CXProgram, resource int32) filetable.File {
	return prgrm.ProgramFileGet(resource)
}

// osFileCommandRun runs OsLibraryCommand on the provider of prgrm, docs/Sandbox.md section 2.
func osFileCommandRun(prgrm *ast.CXProgram) *hostcommand.CommandResult {
	commandResult := &prgrm.ProgramOsLibrary.OsLibraryCommandResult
	prgrm.ProgramHostProviderOf().ProviderCommandRun(&prgrm.ProgramOsLibrary.OsLibraryCommand, commandResult)
	return commandResult
}

// osFilePathRead checks the program path in pathArgument and cleans it into the
// call pool, false for a refused path, which issues no command.
func osFilePathRead(prgrm *ast.CXProgram, pathArgument *ast.CXValue) ([]byte, bool) {
	programPath, _, fileError := ast.ProgramFileSystemPathRead(prgrm, pathArgument, prgrm.ProgramOsLibrary.OsLibraryCallPoolReset())
	return programPath.Text(), fileError == nil
}

// osFilePathCommandRun runs the command commandMake builds from the cleaned
// program path in pathArgument and reports whether it worked.
func osFilePathCommandRun(prgrm *ast.CXProgram, pathArgument *ast.CXValue, commandMake func(path []byte) hostcommand.Command) (*hostcommand.CommandResult, bool) {
	path, valid := osFilePathRead(prgrm, pathArgument)
	if !valid {
		return nil, false
	}
	prgrm.ProgramOsLibrary.OsLibraryCommand = commandMake(path)
	commandResult := osFileCommandRun(prgrm)
	return commandResult, commandResult.CommandResultCode == 0
}

// osFileOpen opens the program path in pathArgument for mode and returns the
// file handle, or -1.
func osFileOpen(prgrm *ast.CXProgram, pathArgument *ast.CXValue, mode int64) int32 {
	path, valid := osFilePathRead(prgrm, pathArgument)
	if !valid {
		return -1
	}
	prgrm.ProgramOsLibrary.OsLibraryCommand = hostcommand.CommandFileOpenMake(path, mode)
	if commandResult := osFileCommandRun(prgrm); commandResult.CommandResultCode == 0 {
		return int32(commandResult.CommandResultResource)
	}
	return -1
}

// osFileRead reads exactly count bytes from the file handle resource. The bytes
// stay valid until the next command.
func osFileRead(prgrm *ast.CXProgram, resource int32, count int64) ([]byte, bool) {
	prgrm.ProgramOsLibrary.OsLibraryCommand = hostcommand.CommandFileReadMake(int64(resource), count)
	commandResult := osFileCommandRun(prgrm)
	return commandResult.CommandResultBytes, commandResult.CommandResultCode == 0
}

// osFileWrite writes content to the file handle resource.
func osFileWrite(prgrm *ast.CXProgram, resource int32, content []byte) bool {
	prgrm.ProgramOsLibrary.OsLibraryCommand = hostcommand.CommandFileWriteMake(int64(resource), content)
	return osFileCommandRun(prgrm).CommandResultCode == 0
}

// osWriteBuffer returns the reused scratch a typed write encodes into.
func osWriteBuffer(prgrm *ast.CXProgram) []byte {
	return prgrm.ProgramOsLibrary.OsLibraryWriteBuffer[:0]
}

// osWriteEncoded writes the encoded value, keeping the scratch it grew.
func osWriteEncoded(prgrm *ast.CXProgram, resource int32, encoded []byte) bool {
	prgrm.ProgramOsLibrary.OsLibraryWriteBuffer = encoded
	return osFileWrite(prgrm, resource, encoded)
}

func OpOsLogFile(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramFileLogEnable(inputs[0].BoolGet(prgrm))
}

func OpOsReadAllText(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	commandResult, read := osFilePathCommandRun(prgrm, &inputs[0], hostcommand.CommandFileReadWholeMake)
	if read {
		outputs[0].StrBytesSet(prgrm, commandResult.CommandResultBytes)
	}
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsOpen(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, osFileOpen(prgrm, &inputs[0], hostcommand.CommandFileOpenModeRead))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsCreate(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, osFileOpen(prgrm, &inputs[0], hostcommand.CommandFileOpenModeCreate))
}

// OpOsOpenReadWrite is os.OpenReadWrite(path str) (handle i32): the file at
// path opened for reading and writing, created when it does not exist, or -1.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsOpenReadWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, osFileOpen(prgrm, &inputs[0], hostcommand.CommandFileOpenModeReadWrite))
}

// OpOsRemove is os.Remove(path str) (removed bool): removes the file or empty
// directory at path inside the sandbox.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsRemove(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	_, removed := osFilePathCommandRun(prgrm, &inputs[0], hostcommand.CommandFileRemoveMake)
	outputs[0].BoolSet(prgrm, removed)
}

// OpOsDirectoryCreate is os.DirectoryCreate(path str) (created bool): creates
// the directory at path and the missing directories above it inside the
// sandbox, true as well when it exists.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsDirectoryCreate(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	_, created := osFilePathCommandRun(prgrm, &inputs[0], hostcommand.CommandDirectoryTreeCreateMake)
	outputs[0].BoolSet(prgrm, created)
}

// OpOsDirectoryRemove is os.DirectoryRemove(path str) (removed bool): removes
// the file or directory at path and everything below it inside the sandbox.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsDirectoryRemove(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	_, removed := osFilePathCommandRun(prgrm, &inputs[0], hostcommand.CommandDirectoryTreeRemoveMake)
	outputs[0].BoolSet(prgrm, removed)
}

// OpOsDirectoryList is os.DirectoryList(path str) (names str, listed bool):
// the entry names of the directory at path inside the sandbox, sorted, each
// on its own line, with '/' after the name of a directory.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsDirectoryList(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var text []byte
	commandResult, listed := osFilePathCommandRun(prgrm, &inputs[0], hostcommand.CommandDirectoryEntriesReadMake)
	if listed {
		text = commandResult.CommandResultBytes
	}
	outputs[0].StrBytesSet(prgrm, text)
	outputs[1].BoolSet(prgrm, listed)
}

func OpOsClose(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramOsLibrary.OsLibraryCommand = hostcommand.CommandFileCloseMake(int64(inputs[0].I32Get(prgrm)))
	outputs[0].BoolSet(prgrm, osFileCommandRun(prgrm).CommandResultCode == 0)
}

// OpOsSync is os.Sync(handle i32) (synced bool): commits what was written to
// the file of handle to stable storage.
func OpOsSync(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramOsLibrary.OsLibraryCommand = hostcommand.CommandFileSyncMake(int64(inputs[0].I32Get(prgrm)))
	outputs[0].BoolSet(prgrm, osFileCommandRun(prgrm).CommandResultCode == 0)
}

func OpOsSeek(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramOsLibrary.OsLibraryCommand = hostcommand.CommandFileSeekMake(int64(inputs[0].I32Get(prgrm)), inputs[1].I64Get(prgrm), int64(inputs[2].I32Get(prgrm)))
	position := int64(-1)
	if commandResult := osFileCommandRun(prgrm); commandResult.CommandResultCode == 0 {
		position = commandResult.CommandResultIntegers[0]
	}
	outputs[0].I64Set(prgrm, position)
}

// OpOsReadStr reads a ui64 length and then that many bytes.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadStr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var strBytes []byte
	resource := inputs[0].I32Get(prgrm)
	sizeHeaderBytes, read := osFileRead(prgrm, resource, 8)
	if read {
		strBytes, read = osFileRead(prgrm, resource, int64(binary.LittleEndian.Uint64(sizeHeaderBytes)))
		if !read {
			strBytes = nil
		}
	}
	outputs[0].StrBytesSet(prgrm, strBytes)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadF64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedFloat float64
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 8)
	if read {
		decodedFloat = math.Float64frombits(binary.LittleEndian.Uint64(content))
	}
	outputs[0].F64Set(prgrm, decodedFloat)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadF32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedFloat float32
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 4)
	if read {
		decodedFloat = math.Float32frombits(binary.LittleEndian.Uint32(content))
	}
	outputs[0].F32Set(prgrm, decodedFloat)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadUI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedUint uint64
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 8)
	if read {
		decodedUint = binary.LittleEndian.Uint64(content)
	}
	outputs[0].UI64Set(prgrm, decodedUint)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadUI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedUint uint32
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 4)
	if read {
		decodedUint = binary.LittleEndian.Uint32(content)
	}
	outputs[0].UI32Set(prgrm, decodedUint)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadUI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedUint uint16
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 2)
	if read {
		decodedUint = binary.LittleEndian.Uint16(content)
	}
	outputs[0].UI16Set(prgrm, decodedUint)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadUI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedUint uint8
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 1)
	if read {
		decodedUint = content[0]
	}
	outputs[0].UI8Set(prgrm, decodedUint)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedInt int64
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 8)
	if read {
		decodedInt = int64(binary.LittleEndian.Uint64(content))
	}
	outputs[0].I64Set(prgrm, decodedInt)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedInt int32
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 4)
	if read {
		decodedInt = int32(binary.LittleEndian.Uint32(content))
	}
	outputs[0].I32Set(prgrm, decodedInt)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedInt int16
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 2)
	if read {
		decodedInt = int16(binary.LittleEndian.Uint16(content))
	}
	outputs[0].I16Set(prgrm, decodedInt)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var decodedInt int8
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 1)
	if read {
		decodedInt = int8(content[0])
	}
	outputs[0].I8Set(prgrm, decodedInt)
	outputs[1].BoolSet(prgrm, read)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadBOOL(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var fileBool bool
	content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), 1)
	if read {
		fileBool = content[0] != 0
	}
	outputs[0].BoolSet(prgrm, fileBool)
	outputs[1].BoolSet(prgrm, read)
}

// OpOsWriteStr writes the length of the str as a ui64 and then its bytes,
// two writes as binary.Write made them before commands.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteStr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	resource := inputs[0].I32Get(prgrm)
	strBytes := inputs[1].StrBytesGet(prgrm)
	written := osWriteEncoded(prgrm, resource, binary.LittleEndian.AppendUint64(osWriteBuffer(prgrm), uint64(len(strBytes)))) && osFileWrite(prgrm, resource, strBytes)
	outputs[0].BoolSet(prgrm, written)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteF64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), binary.LittleEndian.AppendUint64(osWriteBuffer(prgrm), math.Float64bits(inputs[1].F64Get(prgrm)))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteF32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), binary.LittleEndian.AppendUint32(osWriteBuffer(prgrm), math.Float32bits(inputs[1].F32Get(prgrm)))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteUI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), binary.LittleEndian.AppendUint64(osWriteBuffer(prgrm), inputs[1].UI64Get(prgrm))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteUI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), binary.LittleEndian.AppendUint32(osWriteBuffer(prgrm), uint32(inputs[1].I32Get(prgrm)))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteUI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), binary.LittleEndian.AppendUint16(osWriteBuffer(prgrm), inputs[1].UI16Get(prgrm))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteUI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), append(osWriteBuffer(prgrm), inputs[1].UI8Get(prgrm))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), binary.LittleEndian.AppendUint64(osWriteBuffer(prgrm), uint64(inputs[1].I64Get(prgrm)))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), binary.LittleEndian.AppendUint32(osWriteBuffer(prgrm), uint32(inputs[1].I32Get(prgrm)))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), binary.LittleEndian.AppendUint16(osWriteBuffer(prgrm), uint16(inputs[1].I16Get(prgrm)))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), append(osWriteBuffer(prgrm), byte(inputs[1].I8Get(prgrm)))))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteBOOL(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var boolByte byte
	if inputs[1].BoolGet(prgrm) {
		boolByte = 1
	}
	outputs[0].BoolSet(prgrm, osWriteEncoded(prgrm, inputs[0].I32Get(prgrm), append(osWriteBuffer(prgrm), boolByte)))
}

func getSlice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) (outputSlicePointer valuetypes.Pointer, outputSliceOffset valuetypes.Pointer, sizeofElement valuetypes.Pointer, count valuetypes.Pointer) {
	var inp1, out0 *ast.CXArgument

	var inpType, outType valuetypes.Code
	var inpIsSlice, outIsSlice bool
	var inpSizeBytes valuetypes.Pointer
	if inputs[1].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1388.
		inp1 = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(inputs[1].TypeSignature.Meta))

		inpType = inp1.Type
		inpIsSlice = (inp1.AssignmentElementGet(prgrm)).SliceTyped()
		inpSizeBytes = (inp1.AssignmentElementGet(prgrm)).SizeBytes
	} else if inputs[1].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1389.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(inputs[1].TypeSignature.Meta)
		inpType = valuetypes.Code(sliceDetails.Meta)
		inpIsSlice = true
		inpSizeBytes = inpType.Size()
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	if outputs[0].TypeSignature.Type == ast.TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S1390.
		out0 = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(outputs[0].TypeSignature.Meta))

		outType = out0.Type
		outIsSlice = (out0.AssignmentElementGet(prgrm)).SliceTyped()
	} else if outputs[0].TypeSignature.Type == ast.TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S1391.
		sliceDetails := prgrm.CXTypeSignatureArrayFromArrayGet(outputs[0].TypeSignature.Meta)

		outType = valuetypes.Code(sliceDetails.Meta)
		outIsSlice = true
	} else {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeTypeUnknown{})
		return
	}

	if inpType != outType || !inpIsSlice || !outIsSlice {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeInvalidArgument)
		return
	}

	outputSlicePointer = outputs[0].Offset
	sizeofElement = inpSizeBytes
	// The count is a ui64. One past what the heap can hold reads nothing.
	count64 := inputs[2].UI64Get(prgrm)
	if count64 > uint64(ast.SliceElementLimit(prgrm, sizeofElement)) {
		outputSliceOffset = ast.SliceOffsetGet(prgrm, inputs[1].FramePointer, inputs[1].TypeSignature)
		return
	}
	count = valuetypes.Pointer(count64)
	outputSliceOffset = ast.SliceResize(prgrm, outputs[0].FramePointer, outputs[0].TypeSignature, inputs[1].TypeSignature, count, sizeofElement)
	return
}

// osSliceRead reads count elements of elementSizeBytes bytes into the
// output slice of a slice read opcode, decode writing each element as the
// opcode's type.
func osSliceRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue, elementSizeBytes valuetypes.Pointer, decode func(elements []byte, offset valuetypes.Pointer, content []byte)) {
	success := false
	_, outputSliceOffset, sizeofElement, count := getSlice(prgrm, inputs, outputs)
	if count > 0 {
		if content, read := osFileRead(prgrm, inputs[0].I32Get(prgrm), int64(count*elementSizeBytes)); read {
			success = true
			outputSliceElements := ast.SliceElementsGet(prgrm, outputSliceOffset, sizeofElement)
			for i := valuetypes.Pointer(0); i < count; i++ {
				decode(outputSliceElements, i*sizeofElement, content[i*elementSizeBytes:])
			}
		}
	}
	outputs[0].PtrSet(prgrm, outputSliceOffset)
	outputs[1].BoolSet(prgrm, success)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadF64Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 8, osReadF64Decode)
}

func osReadF64Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.F64Write(elements, offset, math.Float64frombits(binary.LittleEndian.Uint64(content)))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadF32Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 4, osReadF32Decode)
}

func osReadF32Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.F32Write(elements, offset, math.Float32frombits(binary.LittleEndian.Uint32(content)))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadUI64Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 8, osReadUI64Decode)
}

func osReadUI64Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.UI64Write(elements, offset, binary.LittleEndian.Uint64(content))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadUI32Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 4, osReadUI32Decode)
}

func osReadUI32Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.UI32Write(elements, offset, binary.LittleEndian.Uint32(content))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadUI16Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 2, osReadUI16Decode)
}

func osReadUI16Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.UI16Write(elements, offset, binary.LittleEndian.Uint16(content))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadUI8Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 1, osReadUI8Decode)
}

func osReadUI8Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.UI8Write(elements, offset, content[0])
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadI64Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 8, osReadI64Decode)
}

func osReadI64Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.I64Write(elements, offset, int64(binary.LittleEndian.Uint64(content)))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadI32Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 4, osReadI32Decode)
}

func osReadI32Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.I32Write(elements, offset, int32(binary.LittleEndian.Uint32(content)))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadI16Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 2, osReadI16Decode)
}

func osReadI16Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.I16Write(elements, offset, int16(binary.LittleEndian.Uint16(content)))
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsReadI8Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceRead(prgrm, inputs, outputs, 1, osReadI8Decode)
}

func osReadI8Decode(elements []byte, offset valuetypes.Pointer, content []byte) {
	valuetypes.I8Write(elements, offset, int8(content[0]))
}

// osSliceWrite writes the elements of the slice in inputs[1],
// elementSizeBytes bytes each, as the SliceXGet getters saw them before
// commands: an empty slice writes nothing and fails. The bytes are the little
// endian elements of program memory, which is what binary.Write wrote.
func osSliceWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue, elementSizeBytes valuetypes.Pointer) {
	success := false
	elements := ast.SliceElementsGet(prgrm, valuetypes.PtrRead(prgrm.Memory, inputs[1].Offset), elementSizeBytes)
	if count := len(elements) / int(elementSizeBytes); count > 0 {
		success = osFileWrite(prgrm, inputs[0].I32Get(prgrm), elements[:count*int(elementSizeBytes)])
	}
	outputs[0].BoolSet(prgrm, success)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteF64Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 8)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteF32Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 4)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteUI64Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 8)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteUI32Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 4)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteUI16Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 2)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteUI8Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 1)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteI64Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 8)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteI32Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 4)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteI16Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 2)
}

// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func OpOsWriteI8Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	osSliceWrite(prgrm, inputs, outputs, 1)
}

// OpOsGetWorkingDirectory is os.GetWorkingDirectory() (dir str): the working
// directory the file system backing gives, ending in the path separator, or
// the empty str when it has none, as the ram disk.
func OpOsGetWorkingDirectory(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	prgrm.ProgramOsLibrary.OsLibraryCommand = hostcommand.CommandWorkingDirectoryReadMake()
	dir := osFileCommandRun(prgrm).CommandResultBytes
	separator := osPathSeparator[:]
	if len(dir) == 0 || dir[len(dir)-1] == os.PathSeparator {
		separator = nil
	}
	outputs[0].StrConcatSet(prgrm, dir, separator)
}

var osPathSeparator = [1]byte{os.PathSeparator}
