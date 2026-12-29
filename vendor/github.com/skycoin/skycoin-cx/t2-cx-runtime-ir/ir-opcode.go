package ir

// Opcode is an image opcode. The numbers are dense and grouped by family so
// a switch over them compiles to a jump table. They are not the language
// opcode numbers of t1-cx-core-opcodetable, which are sparse, fixed for serialized
// programs and have no number for moves, calls or returns. Opcodes exist only
// inside an image and are renumbered freely.
//
// An operand X is the byte offset InstrX, plus the frame pointer when its
// mode bit is set. sp is the first byte after the current frame.
type Opcode uint16

const (
	// OpcodeInvalid is the zero Instr, never valid.
	OpcodeInvalid Opcode = iota
	// OpcodeReturn returns to the caller, or ends the run at the entry.
	OpcodeReturn
	// OpcodeJump continues at pc M.
	OpcodeJump
	// OpcodeJumpIf continues at pc M when the bool at A is true, else at N.
	OpcodeJumpIf
	// OpcodeZero writes N zero bytes at A.
	OpcodeZero
	// OpcodeMove copies N bytes from A to C.
	OpcodeMove
	// OpcodeCallFrame writes N zero bytes at sp, the frame of the next call.
	OpcodeCallFrame
	// OpcodeCallArg copies N bytes from A to sp+C, an input of the next call.
	OpcodeCallArg
	// OpcodeCall calls function M with its frame at sp.
	OpcodeCall
	// OpcodeCallResult copies N bytes from sp+A, an output of the call that
	// just returned, to C.
	OpcodeCallResult
	// OpcodeTestEqual compares N bytes at A with M bytes at B and counts a
	// failed test when they differ. C is the message string.
	OpcodeTestEqual
	// OpcodeAddressIndexStatic writes the address A plus N times the i32 at
	// B to the address slot C. Aux is the length of the array. An index that
	// is not below Aux as a uint32, so also a negative one, stops the run. An
	// address slot is a uint32 in the scratch area.
	OpcodeAddressIndexStatic
	// OpcodeAddressIndex writes the address in slot A plus M, plus N times
	// the i32 at B, to slot C, checked against Aux as
	// OpcodeAddressIndexStatic.
	OpcodeAddressIndex
	// OpcodeAddressDerefStatic writes the pointer at A to slot C. A pointer
	// outside the stack and data segment stops the run.
	OpcodeAddressDerefStatic
	// OpcodeAddressDeref writes the pointer at the address in slot A plus M
	// to slot C, checked as OpcodeAddressDerefStatic.
	OpcodeAddressDeref
	// OpcodeAddressLoad copies N bytes from the address in slot A plus M to
	// C.
	OpcodeAddressLoad
	// OpcodeAddressStore copies N bytes from A to the address in slot C plus
	// M. D is 1, so the loop tells it from OpcodeAddressLoad without
	// reading the opcode again.
	OpcodeAddressStore
	// OpcodeAddressOf writes the address A as a pointer at C.
	OpcodeAddressOf
	// OpcodeAddressPointer writes the address in slot A plus M as a pointer
	// at C. With N set, an address inside a heap object becomes a pointer to
	// the object header, as PointerOfAddress makes it.
	OpcodeAddressPointer
	// OpcodeI32Constant writes M as an i32 at C, the length of an array.
	OpcodeI32Constant
	// OpcodeStrLength writes the byte length of the str at A as an i32 at C.
	OpcodeStrLength
	// OpcodeStrEqual writes at C whether the strs at A and B hold the same
	// bytes, as string.EqualityByByteValue.
	OpcodeStrEqual
	// OpcodeStrEqualByPointer writes at C whether the strs at A and B are the
	// same object, as string.EqualityByHeapPointer.
	OpcodeStrEqualByPointer
	// OpcodeStrOrdering writes at C the i32 bytes.Compare gives for the strs at
	// A and B, as string.OrderingByByteValue.
	OpcodeStrOrdering
	// OpcodeTestStrEqual is OpcodeTestEqual for the bytes of the strs at A
	// and B, as test compares two strs.
	OpcodeTestStrEqual
	// OpcodeStrIndex writes at C the i32 byte index of the first str at B in
	// the str at A, or -1, as string.ByteIndexOfFirstSubstring.
	OpcodeStrIndex
	// OpcodeStrParseI32, OpcodeStrParseI64 and OpcodeStrParseF64 write at C
	// the number the str at A holds, as string.ParseDecimalI32,
	// string.ParseDecimalI64 and string.ParseFloatF64. Text that is not one
	// is StopStrParseInvalid.
	OpcodeStrParseI32
	OpcodeStrParseI64
	OpcodeStrParseF64
	// The host opcodes read the clock of the host or end the run, see docs/IR.md
	// "Host calls". cx build --target=llvm refuses them.
	//
	// OpcodeTimeUnixNano and OpcodeTimeUnixMilli write at C the i64 time of the
	// host clock, as time.UnixNano and time.UnixMilli.
	OpcodeTimeUnixNano
	OpcodeTimeUnixMilli
	// OpcodeOsExit ends the run with the i32 exit code at A, as os.Exit, once
	// the output before it is written. It is StopProgramExit.
	OpcodeOsExit

	// The slice and heap opcodes, see docs/IR.md "Heap". The heap starts at
	// the end of the data segment, as Heap.StartsAt of the old loop, and an
	// object is ObjectHeaderSize bytes of header and then its payload. A
	// slice object holds its capacity and length after the header and then
	// its elements.
	//
	// OpcodeAddressSliceIndexStatic writes to slot C the address of element
	// i32 B of the slice whose object pointer is at A, N bytes per element.
	// An index below 0 or not below the length stops the run, as
	// finalOffsetSliceIndexes does. A nil slice has length 0.
	OpcodeAddressSliceIndexStatic
	// OpcodeAddressSliceIndex is OpcodeAddressSliceIndexStatic for the slice
	// pointer at the address in slot A plus M.
	OpcodeAddressSliceIndex
	// OpcodeSliceLength writes the length of the slice whose pointer is at A
	// as an i32 at C.
	OpcodeSliceLength
	// OpcodeSliceAppend appends M elements of N bytes from B to the slice
	// whose pointer is at A and writes the pointer of the result at C, as
	// OpSliceAppend does. A slice without room is copied to a new object.
	OpcodeSliceAppend
	// OpcodeHeapEscapedAllocate writes a new zeroed object of N payload
	// bytes to the pointer slot A of an escaped local, as EscapedAllocate.
	OpcodeHeapEscapedAllocate
	// OpcodeHeapCollect ends an expression that allocates. It collects
	// the heap when the bytes allocated since the last collection pass the
	// limit, as the tick of the old loop does after the same expression.
	OpcodeHeapCollect
	// OpcodeStrConcatenation writes at C a new str of the bytes of the str
	// at A and then those of the str at B, as string.Concatenation.
	OpcodeStrConcatenation
	// OpcodeSliceOfStr writes at C a new []ui8 of the bytes of the str at A,
	// or a nil slice for an empty str, as string.BytesOfString.
	OpcodeSliceOfStr
	// OpcodeFormatText, OpcodeFormatValue and OpcodeFormatStr are
	// OpcodePrintText, OpcodePrintValue and OpcodePrintStr in PrintStrModeRaw
	// writing to the format buffer of sprintf instead of the output.
	// OpcodeStrOfFormat writes at C a new str of the format buffer and
	// empties it, as sprintf does.
	OpcodeFormatText
	OpcodeFormatValue
	OpcodeFormatStr
	// OpcodeFormatSubstr writes bytes i32 B to i32 C of the str at A to the
	// format buffer, as string.SubstringByByteRange reads them. A range outside
	// the str is StopIndexOutOfRange.
	OpcodeFormatSubstr
	OpcodeStrOfFormat
	// OpcodePrintPlan prints a whole value with the print plan of M bytes of
	// ImageText from N, see PrintPlanKind. OpcodeFormatPlan writes it to the
	// format buffer of sprintf. The value is at A, or at the address in A.
	OpcodePrintPlan
	OpcodeFormatPlan
	// OpcodePrintText writes M bytes of ImageText from N to the output.
	OpcodePrintText
	// OpcodePrintValue writes the value at A, of types.Code M, to the
	// output in the printf verb N, one of d, f, b and v.
	OpcodePrintValue
	// OpcodePrintStr writes the bytes of the str at A to the output. N is a
	// PrintStrMode.
	OpcodePrintStr
	// OpcodeOutputHandOff passes the output of the prints before it on, which
	// the lowering adds after every print in ModeInstant and ModeThread.
	// OpcodeOutputFlush writes the output and waits until it is written, the
	// flush of the program (decision D142).
	OpcodeOutputHandOff
	OpcodeOutputFlush
	// The opcodes of the system libraries that run on vm, decision D119.
	// Each runs on the block at sp, its inputs then its outputs at the
	// offsets of its native function, as a call does. The loader refuses a
	// program whose library the run does not enable, so none checks it.
	//
	// OpcodeCipherHashStateNew writes the i32 handle of a new hash state.
	OpcodeCipherHashStateNew
	// OpcodeCipherHashStateRelease frees the hash state of the i32 handle.
	OpcodeCipherHashStateRelease
	// The net opcodes, one per function of the net library, each on the
	// block as the function lays out its inputs and outputs. A byte buffer
	// input is two pointers, its address and its size.
	OpcodeNetUpdate
	OpcodeNetReadyCount
	OpcodeNetReadyNext
	OpcodeNetClock
	OpcodeNetRead
	OpcodeNetWrite
	OpcodeNetClose
	OpcodeNetTimeoutSet
	OpcodeNetTCPListen
	OpcodeNetTCPDial
	OpcodeNetUDPListen
	OpcodeNetUDPDial
	OpcodeNetUDPReadFrom
	OpcodeNetUDPWriteTo
	OpcodeNetUDPPeerResolve
	OpcodeNetWriteWaitSet
	OpcodeNetReadPauseSet
	// OpcodeFileClose, OpcodeFileSeek and OpcodeFileSync are the file
	// functions that take and return only scalars.
	OpcodeFileClose
	OpcodeFileSeek
	OpcodeFileSync
	// OpcodeFileCreate, OpcodeFileReadAllText, OpcodeFileWriteStr,
	// OpcodeFileWriteUI8Slice and OpcodeFileRemove are os.Create, os.ReadAllText,
	// os.WriteStr, os.WriteUI8Slice and os.Remove, host commands on MachineHostProvider after the path
	// check of the old loop. OpcodeFileReadAllText writes its str to the heap.
	OpcodeFileCreate
	OpcodeFileReadAllText
	OpcodeFileWriteStr
	OpcodeFileWriteUI8Slice
	OpcodeFileRemove
	// OpcodeOsprocRun is osproc.Run, which MachineProgramRun of the host runs.
	// Its output str goes to the heap. It has no language opcode of its own,
	// so an image file or a cxir run refuses it.
	OpcodeOsprocRun
	// OpcodeTerminalArgCount, OpcodeTerminalArgRead and
	// OpcodeTerminalInputLineRead read the program arguments and standard
	// input, decision D142.
	OpcodeTerminalArgCount
	OpcodeTerminalArgRead
	OpcodeTerminalInputLineRead
	// The reflect opcodes, one per function of the reflect library in the
	// order of its opcode numbers, decision D150. InstrAux is the address of
	// the type table in the data segment and InstrN the type number of the
	// value of OpcodeReflectCxTypeOfValueGet.
	OpcodeReflectCxTypeOfValueGet
	OpcodeReflectCxTypeKindGet
	OpcodeReflectCxTypeNameGet
	OpcodeReflectCxTypeSizeInBytesGet
	OpcodeReflectCxTypeAlignmentInBytesGet
	OpcodeReflectCxStructFieldCountGet
	OpcodeReflectCxStructFieldNameGet
	OpcodeReflectCxStructFieldTypeGet
	OpcodeReflectCxStructFieldOffsetInBytesGet
	OpcodeReflectCxStructFieldOrdinalByNameGet
	OpcodeReflectCxStructFieldValueRead
	OpcodeReflectCxStructFieldValueWrite
	OpcodeReflectCxStructMethodCountGet
	OpcodeReflectCxStructMethodNameGet
	OpcodeReflectCxStructMethodFunctionGet
	OpcodeReflectCxArrayLengthGet
	OpcodeReflectCxArrayElementTypeGet
	OpcodeReflectCxSliceElementTypeGet
	OpcodeReflectCxPointerElementTypeGet
	OpcodeReflectCxFunctionNameGet
	OpcodeReflectCxFunctionInputCountGet
	OpcodeReflectCxFunctionInputTypeGet
	OpcodeReflectCxFunctionOutputCountGet
	OpcodeReflectCxFunctionOutputTypeGet
	OpcodeReflectCxStringPoolTextRead
	// The serialize opcodes, one per function of the serialize library in
	// the order of its opcode numbers, decision D150. InstrAux is the address
	// of the type table of the reflect library in the data segment.
	OpcodeSerializeCxSerializeEncodedSizeInBytesGet
	OpcodeSerializeCxSerializeValueEncode
	OpcodeSerializeCxSerializeValueDecode
	// The meta opcodes, one per function of the meta library in the order of
	// its opcode numbers, decision D151. InstrAux is the address of the type
	// table of the reflect library in the data segment, which they write.
	OpcodeMetaCxStructDefinitionBegin
	OpcodeMetaCxStructDefinitionFieldAppend
	OpcodeMetaCxStructDefinitionMethodAppend
	OpcodeMetaCxStructDefinitionFinish
	OpcodeMetaCxArrayTypeCreate
	OpcodeMetaCxSliceTypeCreate
	OpcodeMetaCxPointerTypeCreate
	OpcodeMetaCxFunctionDefinitionBegin
	OpcodeMetaCxFunctionDefinitionInputAppend
	OpcodeMetaCxFunctionDefinitionOutputAppend
	OpcodeMetaCxFunctionDefinitionFinish
	OpcodeMetaCxPackageDefinitionBegin
	OpcodeMetaCxPackageDefinitionFinish
	OpcodeMetaCxPackageDefinitionNameGet
	OpcodeMetaCxStringPoolTextAppend
	// The cxir opcodes, one per function of the cxir library in the order of
	// its opcode numbers, decision D153. They read and build images in the
	// ImageStore of the machine.
	OpcodeCxirCxProgramImageCurrentGet
	OpcodeCxirCxProgramImageCreate
	OpcodeCxirCxProgramImageFunctionCountGet
	OpcodeCxirCxProgramImageEntryMainFunctionGet
	OpcodeCxirCxProgramImageEntryInitFunctionGet
	OpcodeCxirCxProgramImageStackSizeInBytesGet
	OpcodeCxirCxProgramImageDataStartGet
	OpcodeCxirCxProgramImageDataRead
	OpcodeCxirCxProgramImageDataWrite
	OpcodeCxirCxProgramImageFileEncode
	OpcodeCxirCxProgramImageFileDecode
	OpcodeCxirCxProgramImageRun
	OpcodeCxirCxProgramFunctionNameGet
	OpcodeCxirCxProgramFunctionFrameSizeInBytesGet
	OpcodeCxirCxProgramFunctionInputCountGet
	OpcodeCxirCxProgramFunctionInputSlotRead
	OpcodeCxirCxProgramFunctionOutputCountGet
	OpcodeCxirCxProgramFunctionOutputSlotRead
	OpcodeCxirCxProgramFunctionLocalCountGet
	OpcodeCxirCxProgramFunctionLocalRead
	OpcodeCxirCxProgramFunctionAppend
	OpcodeCxirCxProgramFunctionInstructionCountGet
	OpcodeCxirCxProgramFunctionInstructionRead
	OpcodeCxirCxProgramFunctionInstructionWrite
	OpcodeCxirCxProgramFunctionInstructionAppend
	OpcodeCxirCxOpcodeNameGet
	OpcodeCxirCxOpcodeByNameGet
	OpcodeCxirCxOpcodeLibraryRequiredGet
	OpcodeCxirCxSourceLineAtProgramCounterRead
	OpcodeCxirCxSourceFileNameGet
	OpcodeCxirCxProgramImageEntryMainFunctionSet
	OpcodeCxirCxProgramLocalNameGet
	OpcodeCxirCxStringPoolTextAppend
	OpcodeCxirCxStringPoolTextRead
	OpcodeCxirCxProgramImageRelease
	// The compiler opcodes, one per function of the compiler library in the
	// order of its opcode numbers, decision D152. They drive the Go compiler
	// through the runner of the machine and keep their images in its
	// ImageStore. InstrAux is the address of the type table of reflect.
	OpcodeCompilerCxCompilerSourceFileAppend
	OpcodeCompilerCxCompilerSourceParse
	OpcodeCompilerCxCompilerProgramTypeCheck
	OpcodeCompilerCxCompilerProgramLower
	OpcodeCompilerCxCompilerProgramCompile
	OpcodeCompilerCxCompilerErrorCountGet
	OpcodeCompilerCxCompilerErrorMessageRead
	OpcodeCompilerCxCompilerErrorSourceLineGet
	OpcodeCompilerCxAstPackageCountGet
	OpcodeCompilerCxAstPackageNameGet
	OpcodeCompilerCxAstPackageFunctionCountGet
	OpcodeCompilerCxAstPackageFunctionGet
	OpcodeCompilerCxAstPackageStructCountGet
	OpcodeCompilerCxAstPackageStructGet
	OpcodeCompilerCxAstPackageGlobalCountGet
	OpcodeCompilerCxAstPackageGlobalNameGet
	OpcodeCompilerCxCompilerAstRelease
	// The commands of the host ABI in the order of their numbers. N instructions
	// after a command of fixed size copy its fields, an OpcodeCallArg from A to C
	// of the struct per input, then an OpcodeCallResult from A of the struct to C
	// per output or error taken. One with bytes has a packed block at sp.
	// The random command with M set is a rand opcode: M is the type of the
	// number it writes at C, from the range A to B. An image file refuses it.
	OpcodeHostAbiTestSumProduct
	OpcodeHostAbiStringCreate
	OpcodeHostAbiStringReferenceRemove
	OpcodeHostAbiBufferCreate
	OpcodeHostAbiBufferReferenceAdd
	OpcodeHostAbiBufferReferenceRemove
	OpcodeHostAbiBufferBytesWrite
	OpcodeHostAbiBufferBytesRead
	OpcodeHostAbiFileOpenRead
	OpcodeHostAbiFileOpenWrite
	OpcodeHostAbiFileOpenAppend
	OpcodeHostAbiFileCreate
	OpcodeHostAbiFileClose
	OpcodeHostAbiFileBytesRead
	OpcodeHostAbiFileBytesWrite
	OpcodeHostAbiFileSizeRead
	OpcodeHostAbiFileRemove
	OpcodeHostAbiClockMonotonicNanosecondsRead
	OpcodeHostAbiRandomI64Generate
	OpcodeHostAbiClockWallNanosecondsRead
	OpcodeHostAbiClockMonotonicNanosecondsWait
	// OpcodeExtensionCall runs the vm form of the registered function InstrN on
	// the block at sp, through the MachineExtensionCall of the host.
	OpcodeExtensionCall
	// OpcodeOldLoopOperatorRun runs the native operator of the atomic operator
	// InstrN, expression InstrM of its function, on the handler of the old
	// loop, through the MachineOldLoopOperatorRun of the host, with its
	// operands in the frame at fp. Only a run in the process that compiled
	// the program has one, so an image file refuses it.
	OpcodeOldLoopOperatorRun
	// OpcodeFunctionValueCall calls the function whose CXFunctionGid is the
	// i64 at A, f(x) for a function value f (skycoin-cx#895), with its frame
	// at sp. The OpcodeCallFrame before it zeroed the InstrN bytes of the
	// inputs and outputs, and the call zeroes the rest of the frame. A value
	// that names no function of the image stops with StopFunctionValueNil.
	// Only a run in the process that compiled the program has one, so an
	// image file refuses it.
	OpcodeFunctionValueCall
	// OpcodeBoolNot and the rest of the bool family read A and B and write C.
	OpcodeBoolNot
	OpcodeBoolAnd
	OpcodeBoolOr
	OpcodeBoolEq
	OpcodeBoolUneq
	OpcodeBoolPrint

	// The scalar families read A and B and write C. Print writes A and a new
	// line to the output. Each family keeps the order of its language names.
	OpcodeI8Add
	OpcodeI8Sub
	OpcodeI8Mul
	OpcodeI8Div
	OpcodeI8Mod
	OpcodeI8Neg
	OpcodeI8Abs
	OpcodeI8Max
	OpcodeI8Min
	OpcodeI8Eq
	OpcodeI8Uneq
	OpcodeI8Lt
	OpcodeI8Lteq
	OpcodeI8Gt
	OpcodeI8Gteq
	OpcodeI8BitAnd
	OpcodeI8BitOr
	OpcodeI8BitXor
	OpcodeI8BitClear
	OpcodeI8BitShl
	OpcodeI8BitShr
	OpcodeI8Print
	OpcodeI16Add
	OpcodeI16Sub
	OpcodeI16Mul
	OpcodeI16Div
	OpcodeI16Mod
	OpcodeI16Neg
	OpcodeI16Abs
	OpcodeI16Max
	OpcodeI16Min
	OpcodeI16Eq
	OpcodeI16Uneq
	OpcodeI16Lt
	OpcodeI16Lteq
	OpcodeI16Gt
	OpcodeI16Gteq
	OpcodeI16BitAnd
	OpcodeI16BitOr
	OpcodeI16BitXor
	OpcodeI16BitClear
	OpcodeI16BitShl
	OpcodeI16BitShr
	OpcodeI16Print
	OpcodeI32Add
	OpcodeI32Sub
	OpcodeI32Mul
	OpcodeI32Div
	OpcodeI32Mod
	OpcodeI32Neg
	OpcodeI32Abs
	OpcodeI32Max
	OpcodeI32Min
	OpcodeI32Eq
	OpcodeI32Uneq
	OpcodeI32Lt
	OpcodeI32Lteq
	OpcodeI32Gt
	OpcodeI32Gteq
	OpcodeI32BitAnd
	OpcodeI32BitOr
	OpcodeI32BitXor
	OpcodeI32BitClear
	OpcodeI32BitShl
	OpcodeI32BitShr
	OpcodeI32Print
	OpcodeI64Add
	OpcodeI64Sub
	OpcodeI64Mul
	OpcodeI64Div
	OpcodeI64Mod
	OpcodeI64Neg
	OpcodeI64Abs
	OpcodeI64Max
	OpcodeI64Min
	OpcodeI64Eq
	OpcodeI64Uneq
	OpcodeI64Lt
	OpcodeI64Lteq
	OpcodeI64Gt
	OpcodeI64Gteq
	OpcodeI64BitAnd
	OpcodeI64BitOr
	OpcodeI64BitXor
	OpcodeI64BitClear
	OpcodeI64BitShl
	OpcodeI64BitShr
	OpcodeI64Print
	OpcodeUI8Add
	OpcodeUI8Sub
	OpcodeUI8Mul
	OpcodeUI8Div
	OpcodeUI8Mod
	OpcodeUI8Max
	OpcodeUI8Min
	OpcodeUI8Eq
	OpcodeUI8Uneq
	OpcodeUI8Lt
	OpcodeUI8Lteq
	OpcodeUI8Gt
	OpcodeUI8Gteq
	OpcodeUI8BitAnd
	OpcodeUI8BitOr
	OpcodeUI8BitXor
	OpcodeUI8BitClear
	OpcodeUI8BitShl
	OpcodeUI8BitShr
	OpcodeUI8Print
	OpcodeUI16Add
	OpcodeUI16Sub
	OpcodeUI16Mul
	OpcodeUI16Div
	OpcodeUI16Mod
	OpcodeUI16Max
	OpcodeUI16Min
	OpcodeUI16Eq
	OpcodeUI16Uneq
	OpcodeUI16Lt
	OpcodeUI16Lteq
	OpcodeUI16Gt
	OpcodeUI16Gteq
	OpcodeUI16BitAnd
	OpcodeUI16BitOr
	OpcodeUI16BitXor
	OpcodeUI16BitClear
	OpcodeUI16BitShl
	OpcodeUI16BitShr
	OpcodeUI16Print
	OpcodeUI32Add
	OpcodeUI32Sub
	OpcodeUI32Mul
	OpcodeUI32Div
	OpcodeUI32Mod
	OpcodeUI32Max
	OpcodeUI32Min
	OpcodeUI32Eq
	OpcodeUI32Uneq
	OpcodeUI32Lt
	OpcodeUI32Lteq
	OpcodeUI32Gt
	OpcodeUI32Gteq
	OpcodeUI32BitAnd
	OpcodeUI32BitOr
	OpcodeUI32BitXor
	OpcodeUI32BitClear
	OpcodeUI32BitShl
	OpcodeUI32BitShr
	OpcodeUI32Print
	OpcodeUI64Add
	OpcodeUI64Sub
	OpcodeUI64Mul
	OpcodeUI64Div
	OpcodeUI64Mod
	OpcodeUI64Max
	OpcodeUI64Min
	OpcodeUI64Eq
	OpcodeUI64Uneq
	OpcodeUI64Lt
	OpcodeUI64Lteq
	OpcodeUI64Gt
	OpcodeUI64Gteq
	OpcodeUI64BitAnd
	OpcodeUI64BitOr
	OpcodeUI64BitXor
	OpcodeUI64BitClear
	OpcodeUI64BitShl
	OpcodeUI64BitShr
	OpcodeUI64Print
	OpcodeF32Add
	OpcodeF32Sub
	OpcodeF32Mul
	OpcodeF32Div
	OpcodeF32Mod
	OpcodeF32Neg
	OpcodeF32Abs
	OpcodeF32Max
	OpcodeF32Min
	OpcodeF32Eq
	OpcodeF32Uneq
	OpcodeF32Lt
	OpcodeF32Lteq
	OpcodeF32Gt
	OpcodeF32Gteq
	OpcodeF32Print
	OpcodeF64Add
	OpcodeF64Sub
	OpcodeF64Mul
	OpcodeF64Div
	OpcodeF64Mod
	OpcodeF64Neg
	OpcodeF64Abs
	OpcodeF64Max
	OpcodeF64Min
	OpcodeF64Eq
	OpcodeF64Uneq
	OpcodeF64Lt
	OpcodeF64Lteq
	OpcodeF64Gt
	OpcodeF64Gteq
	OpcodeF64Print
	OpcodeI8ToI16
	OpcodeI8ToI32
	OpcodeI8ToI64
	OpcodeI8ToUI8
	OpcodeI8ToUI16
	OpcodeI8ToUI32
	OpcodeI8ToUI64
	OpcodeI8ToF32
	OpcodeI8ToF64
	OpcodeI16ToI8
	OpcodeI16ToI32
	OpcodeI16ToI64
	OpcodeI16ToUI8
	OpcodeI16ToUI16
	OpcodeI16ToUI32
	OpcodeI16ToUI64
	OpcodeI16ToF32
	OpcodeI16ToF64
	OpcodeI32ToI8
	OpcodeI32ToI16
	OpcodeI32ToI64
	OpcodeI32ToUI8
	OpcodeI32ToUI16
	OpcodeI32ToUI32
	OpcodeI32ToUI64
	OpcodeI32ToF32
	OpcodeI32ToF64
	OpcodeI64ToI8
	OpcodeI64ToI16
	OpcodeI64ToI32
	OpcodeI64ToUI8
	OpcodeI64ToUI16
	OpcodeI64ToUI32
	OpcodeI64ToUI64
	OpcodeI64ToF32
	OpcodeI64ToF64
	OpcodeUI8ToI8
	OpcodeUI8ToI16
	OpcodeUI8ToI32
	OpcodeUI8ToI64
	OpcodeUI8ToUI16
	OpcodeUI8ToUI32
	OpcodeUI8ToUI64
	OpcodeUI8ToF32
	OpcodeUI8ToF64
	OpcodeUI16ToI8
	OpcodeUI16ToI16
	OpcodeUI16ToI32
	OpcodeUI16ToI64
	OpcodeUI16ToUI8
	OpcodeUI16ToUI32
	OpcodeUI16ToUI64
	OpcodeUI16ToF32
	OpcodeUI16ToF64
	OpcodeUI32ToI8
	OpcodeUI32ToI16
	OpcodeUI32ToI32
	OpcodeUI32ToI64
	OpcodeUI32ToUI8
	OpcodeUI32ToUI16
	OpcodeUI32ToUI64
	OpcodeUI32ToF32
	OpcodeUI32ToF64
	OpcodeUI64ToI8
	OpcodeUI64ToI16
	OpcodeUI64ToI32
	OpcodeUI64ToI64
	OpcodeUI64ToUI8
	OpcodeUI64ToUI16
	OpcodeUI64ToUI32
	OpcodeUI64ToF32
	OpcodeUI64ToF64
	OpcodeF32ToI8
	OpcodeF32ToI16
	OpcodeF32ToI32
	OpcodeF32ToI64
	OpcodeF32ToUI8
	OpcodeF32ToUI16
	OpcodeF32ToUI32
	OpcodeF32ToUI64
	OpcodeF32ToF64
	OpcodeF64ToI8
	OpcodeF64ToI16
	OpcodeF64ToI32
	OpcodeF64ToI64
	OpcodeF64ToUI8
	OpcodeF64ToUI16
	OpcodeF64ToUI32
	OpcodeF64ToUI64
	OpcodeF64ToF32

	// The bitwise complement, the unary ^ of Go, language version 2611300002.
	OpcodeI8BitNot
	OpcodeI16BitNot
	OpcodeI32BitNot
	OpcodeI64BitNot
	OpcodeUI8BitNot
	OpcodeUI16BitNot
	OpcodeUI32BitNot
	OpcodeUI64BitNot

	// The IEEE 754 bit casts of math.Float64bits and the like, language version
	// 2611300003.
	OpcodeF64Bits
	OpcodeF64OfBits
	OpcodeF32Bits
	OpcodeF32OfBits

	// The float math of package math that the old loop runs, f32 in float64
	// as math takes it. They run in slow. isnan, sqrt and floor are exact, and
	// OpcodeFloatMathGoFirst to OpcodeFloatMathGoLast are not correctly rounded.
	OpcodeF32Isnan
	OpcodeF32Sqrt
	OpcodeF32Floor
	OpcodeF64Isnan
	OpcodeF64Sqrt
	OpcodeF64Floor
	OpcodeF32Pow
	OpcodeF32Acos
	OpcodeF32Cos
	OpcodeF32Asin
	OpcodeF32Sin
	OpcodeF32Log
	OpcodeF32Log2
	OpcodeF32Log10
	OpcodeF32Exp
	OpcodeF32Tan
	OpcodeF32Atan
	OpcodeF32Atan2
	OpcodeF32Tanh
	OpcodeF64Pow
	OpcodeF64Acos
	OpcodeF64Cos
	OpcodeF64Asin
	OpcodeF64Sin
	OpcodeF64Log
	OpcodeF64Log2
	OpcodeF64Log10
	OpcodeF64Exp
	OpcodeF64Tan
	OpcodeF64Atan
	OpcodeF64Atan2
	OpcodeF64Tanh

	// OpcodeCount is one past the last opcode.
	OpcodeCount
)

// OpcodeReflect reports whether op is an opcode of the reflect library.
func OpcodeReflect(op Opcode) bool {
	return op >= OpcodeReflectFirst && op <= OpcodeReflectLast
}

// OpcodeSerialize reports whether op is an opcode of the serialize library.
func OpcodeSerialize(op Opcode) bool {
	return op >= OpcodeSerializeFirst && op <= OpcodeSerializeLast
}

// OpcodeTypeTableReads reports whether op reads the type table of the
// reflect library, an opcode of the reflect or the serialize library.
func OpcodeTypeTableReads(op Opcode) bool {
	return OpcodeReflect(op) || OpcodeSerialize(op)
}

// OpcodeMeta reports whether op is an opcode of the meta library.
func OpcodeMeta(op Opcode) bool {
	return op >= OpcodeMetaFirst && op <= OpcodeMetaLast
}

// OpcodeTypeTableUses reports whether op reads or writes the type table of
// the reflect library, an opcode of the reflect, serialize, meta or compiler
// library. The compiler library adds the types of a parsed program (D152).
func OpcodeTypeTableUses(op Opcode) bool {
	return OpcodeTypeTableReads(op) || OpcodeMeta(op) || OpcodeCompiler(op)
}

// OpcodeLibrary reports whether op is an opcode of a system library or a
// registered function.
func OpcodeLibrary(op Opcode) bool {
	return op >= OpcodeLibraryFirst && op <= OpcodeLibraryLast || op == OpcodeExtensionCall
}

// OpcodeCxir reports whether op is an opcode of the cxir library.
func OpcodeCxir(op Opcode) bool {
	return op >= OpcodeCxirFirst && op <= OpcodeCxirLast
}

// OpcodeHostAbi reports whether op is a command of the host ABI.
func OpcodeHostAbi(op Opcode) bool {
	return op >= OpcodeHostAbiFirst && op <= OpcodeHostAbiLast
}

// OpcodeCompiler reports whether op is an opcode of the compiler library.
func OpcodeCompiler(op Opcode) bool {
	return op >= OpcodeCompilerFirst && op <= OpcodeCompilerLast
}

// OpcodeStr reports whether op is a str opcode that allocates nothing.
func OpcodeStr(op Opcode) bool {
	return op >= OpcodeStrFirst && op <= OpcodeStrLast
}

// OpcodeClock reports whether op reads the clock of the host.
func OpcodeClock(op Opcode) bool {
	return op == OpcodeTimeUnixNano || op == OpcodeTimeUnixMilli
}

// OpcodeHost reports whether op reads the clock of the host or ends the run.
func OpcodeHost(op Opcode) bool {
	return op >= OpcodeHostFirst && op <= OpcodeHostLast
}

// OpcodeHeap reports whether op is a slice or heap opcode.
func OpcodeHeap(op Opcode) bool {
	return op >= OpcodeHeapFirst && op <= OpcodeHeapLast
}

// OpcodeFloatMathGo reports whether op is float math that follows Go's math
// package bit for bit, which has no native form.
func OpcodeFloatMathGo(op Opcode) bool {
	return op >= OpcodeFloatMathGoFirst && op <= OpcodeFloatMathGoLast
}
