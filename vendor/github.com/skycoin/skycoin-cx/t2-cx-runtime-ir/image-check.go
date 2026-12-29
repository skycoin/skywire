package ir

import (
	"math"
)

// ImageCheckProblemMessages describes each problem. Read only.
var ImageCheckProblemMessages = [ImageCheckProblemCount]ImageProblemDescriptionText{
	ImageCheckProblemNone:      "",
	ImageCheckProblemLayout:    "the stack, data and scratch of the image do not fit its memory",
	ImageCheckProblemEntry:     "an entry of the image is no function with code",
	ImageCheckProblemTables:    "a function of the image has lines, variables or a frame outside the image",
	ImageCheckProblemOpcode:    "the image has an invalid opcode",
	ImageCheckProblemEnd:       "a function of the image does not end with a return or a jump",
	ImageCheckProblemJump:      "the image jumps outside a function",
	ImageCheckProblemCall:      "the image calls outside a prepared frame",
	ImageCheckProblemOperand:   "the image has an operand outside its memory or frame",
	ImageCheckProblemText:      "the image prints text it does not hold",
	ImageCheckProblemOperation: "the image uses a library operation it does not enable",
	ImageCheckProblemSize:      "a function of the image is too long",
}

// ImageCheckTailSizeBytes is the memory a machine keeps after the scratch. A
// library opcode reads and writes at most this many bytes of its block at
// sp, and a scalar operand at the end of a frame or of the memory at most 8.
const ImageCheckTailSizeBytes = 128

// imageCheckScalarSizeBytes is the widest scalar an operand of a scalar opcode
// reads or writes.
const imageCheckScalarSizeBytes = 8

// ImageCheckLabelWords returns the uint64 words of labels ImageCheck needs
// for the longest function of image.
func ImageCheckLabelWords(image *Image) int {
	longest := 0
	for i := range image.ImageFuncs {
		longest = max(longest, len(image.ImageFuncs[i].FuncCode))
	}
	return (longest + 63) / 64
}

// ImageCheck is the loader check of an image that did not come from the
// compiler, run once before the run (decision D153). It checks what vm
// trusts: the layout, the entries and tables, every opcode, jump, call and
// operand, the text a print reads and the library opcodes against
// ImageOperationsEnabled. An image that passes cannot make vm index outside
// its memory, code or tables. labels is scratch of ImageCheckLabelWords
// words, so the check allocates nothing.
func ImageCheck(image *Image, labels []uint64) ImageCheckProblem {
	memory := uint64(image.ImageDataStart) + uint64(len(image.ImageData)) + uint64(image.ImageHeapSizeBytes) + uint64(len(image.ImageTypeTable)) + uint64(image.ImageScratchSizeBytes)
	if image.ImageDataStart < image.ImageStackSizeBytes || memory+ImageCheckTailSizeBytes > math.MaxUint32 {
		return ImageCheckProblemLayout
	}
	if !imageCheckEntry(image, image.ImageEntryMain) || (image.ImageEntryInit != ImageFuncNone && !imageCheckEntry(image, image.ImageEntryInit)) {
		return ImageCheckProblemEntry
	}
	for function := range image.ImageFuncs {
		if problem := imageCheckFunction(image, uint32(function), memory, labels); problem != ImageCheckProblemNone {
			return problem
		}
	}
	return ImageCheckProblemNone
}

// ImageCheckNames checks that the lines and variables of image name files
// and variables of its name tables, which a runner reads to print an error.
// ImageCheck leaves them out, as a run reads no name.
func ImageCheckNames(image *Image) ImageCheckProblem {
	for _, line := range image.ImageLines {
		if uint64(line.LineFile) >= uint64(len(image.ImageFileNames)) {
			return ImageCheckProblemTables
		}
	}
	for _, local := range image.ImageLocals {
		if uint64(local.LocalName) >= uint64(len(image.ImageLocalNames)) || uint64(local.LocalTypeName) >= uint64(len(image.ImageLocalNames)) {
			return ImageCheckProblemTables
		}
	}
	return ImageCheckProblemNone
}

// imageCheckEntry reports whether entry is a function with code.
func imageCheckEntry(image *Image, entry uint32) bool {
	return uint64(entry) < uint64(len(image.ImageFuncs)) && len(image.ImageFuncs[entry].FuncCode) > 0
}

// imageCheckFunction checks one function, see ImageCheck.
func imageCheckFunction(image *Image, function uint32, memory uint64, labels []uint64) ImageCheckProblem {
	fn := &image.ImageFuncs[function]
	if uint64(fn.FuncLineFirst)+uint64(fn.FuncLineCount) > uint64(len(image.ImageLines)) ||
		uint64(fn.FuncLocalFirst)+uint64(fn.FuncLocalCount) > uint64(len(image.ImageLocals)) || fn.FuncFrameSizeBytes > image.ImageStackSizeBytes {
		return ImageCheckProblemTables
	}
	code := fn.FuncCode
	if len(code) == 0 {
		return ImageCheckProblemNone
	}
	words := (len(code) + 63) / 64
	if words > len(labels) {
		return ImageCheckProblemSize
	}
	clear(labels[:words])
	count := uint32(len(code))
	for pc := range code {
		in := &code[pc]
		switch in.InstrOpcode {
		case OpcodeJump:
			if in.InstrM >= count {
				return ImageCheckProblemJump
			}
			labels[in.InstrM/64] |= 1 << (in.InstrM % 64)
		case OpcodeJumpIf:
			if in.InstrM >= count || in.InstrN >= count {
				return ImageCheckProblemJump
			}
			labels[in.InstrM/64] |= 1 << (in.InstrM % 64)
			labels[in.InstrN/64] |= 1 << (in.InstrN % 64)
		}
	}
	if last := code[len(code)-1].InstrOpcode; last != OpcodeReturn && last != OpcodeJump {
		return ImageCheckProblemEnd
	}
	operands := imageCheckOperands{memory: memory, frame: uint64(fn.FuncFrameSizeBytes)}
	// pending is the frame of the call being prepared and returned the frame
	// of the call that returned last, -1 when there is none. A jump target
	// starts a block, which knows neither.
	pending, returned := int64(-1), int64(-1)
	// commandEnd is one past the operands of the last host ABI command, which no
	// jump may enter.
	commandEnd := 0
	for pc := range code {
		if labels[pc/64]&(1<<(pc%64)) != 0 {
			if pc < commandEnd {
				return ImageCheckProblemCall
			}
			pending, returned = -1, -1
		}
		in := &code[pc]
		op := in.InstrOpcode
		switch {
		case pc < commandEnd:
			// imageCheckHostAbiOperands checked it with its command.
		case op == OpcodeInvalid || op >= OpcodeCount || op == OpcodeOldLoopOperatorRun || op == OpcodeFunctionValueCall:
			// An image file has no program whose old loop could run the operator,
			// and its function values are not checked (skycoin-cx#895).
			return ImageCheckProblemOpcode
		case OpcodeHeap(op) && image.ImageHeapSizeBytes == 0:
			// An image file holds no heap, see docs/IR.md "Heap".
			return ImageCheckProblemOpcode
		case op == OpcodeCallFrame:
			pending = int64(in.InstrN)
		case op == OpcodeCallArg:
			if pending < 0 || uint64(in.InstrC)+uint64(in.InstrN) > uint64(pending) {
				return ImageCheckProblemCall
			}
		case op == OpcodeCall:
			if !imageCheckEntry(image, in.InstrM) || pending < int64(image.ImageFuncs[in.InstrM].FuncFrameSizeBytes) {
				return ImageCheckProblemCall
			}
			pending, returned = -1, pending
		case op == OpcodeCallResult:
			if returned < 0 || uint64(in.InstrA)+uint64(in.InstrN) > uint64(returned) {
				return ImageCheckProblemCall
			}
		case OpcodeHostAbi(op) && !OpcodeHostAbiCommandType(op).CommandTypeVariable():
			if !image.ImageOperationsEnabled.OpcodeSetContains(OpcodeLibraryOperation(op)) {
				return ImageCheckProblemOperation
			}
			if in.InstrM != 0 || uint64(pc)+1+uint64(in.InstrN) > uint64(count) || !imageCheckHostAbiOperands(op, code[pc+1:pc+1+int(in.InstrN)]) {
				return ImageCheckProblemCall
			}
			commandEnd = pc + 1 + int(in.InstrN)
		case OpcodeLibrary(op):
			if pending < 0 {
				return ImageCheckProblemCall
			}
			if !image.ImageOperationsEnabled.OpcodeSetContains(OpcodeLibraryOperation(op)) {
				return ImageCheckProblemOperation
			}
			pending, returned = -1, pending
		case op == OpcodePrintText, op == OpcodeFormatText, op == OpcodePrintPlan, op == OpcodeFormatPlan:
			if uint64(in.InstrN)+uint64(in.InstrM) > uint64(len(image.ImageText)) {
				return ImageCheckProblemText
			}
		}
		if !operands.instrValid(in) {
			return ImageCheckProblemOperand
		}
	}
	return ImageCheckProblemNone
}
