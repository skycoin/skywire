package ir

import (
	"bytes"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-output"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// ImageFileVersion is the layout version of an image file. Opcode numbers
// change from one cx version to the next, so a file also stores OpcodeCount
// and InstrSizeBytes, and ImageFileDecode refuses a file whose values differ.
const ImageFileVersion = 3

// ImageFileEncode returns image as bytes that ImageFileDecode reads back,
// every field little endian in declaration order.
func ImageFileEncode(image *Image) []byte {
	file := make([]byte, ImageFileEncodedSize(image))
	ImageFileEncodeInto(file, image)
	return file
}

// ImageFileEncodedSize returns the size of the file ImageFileEncode writes.
func ImageFileEncodedSize(image *Image) int {
	writer := imageFileWriter{}
	writer.imageWrite(image)
	return writer.imageFileWriterAt
}

// ImageFileEncodeInto writes the file of image into file, which holds at
// least ImageFileEncodedSize bytes, and returns its size, -1 when file is
// shorter. It allocates nothing (D153).
func ImageFileEncodeInto(file []byte, image *Image) int {
	fileSizeBytes := ImageFileEncodedSize(image)
	if len(file) < fileSizeBytes {
		return -1
	}
	writer := imageFileWriter{imageFileWriterBytes: file}
	writer.imageWrite(image)
	return fileSizeBytes
}

// imageFileMagicBytes starts every image file, see docs/Microcontrollers.md.
// The run path compares and writes it without a string.
var imageFileMagicBytes = [...]byte{'C', 'X', 'I', 'M', 'A', 'G', 'E', 0}

// ImageFileProblemMessages describes each problem. Read only.
var ImageFileProblemMessages = [...]ImageProblemDescriptionText{
	ImageFileProblemNone:      "",
	ImageFileProblemMagic:     "not a cx image file",
	ImageFileProblemVersion:   "the image file was written by another cx version, build it again",
	ImageFileProblemTruncated: "the image file is truncated or damaged",
}

// ImageFileDecode reads an image that ImageFileEncode wrote. The image keeps
// slices of file for its data and text, so file must not change after.
func ImageFileDecode(file []byte) (Image, ImageFileProblem) {
	var image Image
	if len(file) < len(imageFileMagicBytes) || !bytes.Equal(file[:len(imageFileMagicBytes)], imageFileMagicBytes[:]) {
		return image, ImageFileProblemMagic
	}
	reader := &imageFileReader{imageFileReaderBytes: file[len(imageFileMagicBytes):]}
	version, opcodeCount, instrSizeBytes := reader.uint32Read(), reader.uint32Read(), reader.uint32Read()
	if reader.imageFileReaderShort {
		return image, ImageFileProblemTruncated
	}
	if version != ImageFileVersion || opcodeCount != uint32(OpcodeCount) || instrSizeBytes != InstrSizeBytes {
		return image, ImageFileProblemVersion
	}
	image.ImageFuncs = make([]Func, reader.countRead(4))
	for i := range image.ImageFuncs {
		fn := &image.ImageFuncs[i]
		fn.FuncCode = make([]Instr, reader.countRead(InstrSizeBytes))
		for j := range fn.FuncCode {
			in := &fn.FuncCode[j]
			in.InstrOpcode, in.InstrMode = Opcode(reader.uint16Read()), InstrMode(reader.uint16Read())
			in.InstrA, in.InstrB, in.InstrC, in.InstrD = reader.uint32Read(), reader.uint32Read(), reader.uint32Read(), reader.uint32Read()
			in.InstrN, in.InstrM, in.InstrAux = reader.uint32Read(), reader.uint32Read(), reader.uint32Read()
		}
		fn.FuncFrameSizeBytes = reader.uint32Read()
		fn.FuncInputs, fn.FuncOutputs = reader.slotsRead(), reader.slotsRead()
		fn.FuncLineFirst, fn.FuncLineCount = reader.uint32Read(), reader.uint32Read()
		fn.FuncLocalFirst, fn.FuncLocalCount = reader.uint32Read(), reader.uint32Read()
	}
	image.ImageData = reader.bytesRead()
	image.ImageDataStart, image.ImageStackSizeBytes, image.ImageScratchSizeBytes = reader.uint32Read(), reader.uint32Read(), reader.uint32Read()
	image.ImageText = reader.bytesRead()
	image.ImageEntryInit, image.ImageEntryMain = reader.uint32Read(), reader.uint32Read()
	image.ImageLines = make([]Line, reader.countRead(12))
	for i := range image.ImageLines {
		image.ImageLines[i] = Line{LinePc: reader.uint32Read(), LineFile: reader.uint32Read(), LineSourceIndex: reader.uint32Read()}
	}
	image.ImageFileNames, image.ImageFuncNames = reader.stringsRead(), reader.stringsRead()
	image.ImageLocals = make([]Local, reader.countRead(20))
	for i := range image.ImageLocals {
		local := &image.ImageLocals[i]
		local.LocalOffset, local.LocalSizeBytes = reader.uint32Read(), reader.uint32Read()
		local.LocalName, local.LocalTypeName = reader.uint32Read(), reader.uint32Read()
		local.LocalType = valuetypes.Code(int32(reader.uint32Read()))
	}
	image.ImageLocalNames = reader.stringsRead()
	image.ImageReadOnly = make([]Span, reader.countRead(8))
	for i := range image.ImageReadOnly {
		image.ImageReadOnly[i] = Span{SpanStart: reader.uint32Read(), SpanEnd: reader.uint32Read()}
	}
	if wordCount := reader.uint32Read(); !reader.imageFileReaderShort && wordCount != opcodetable.OpcodeSetWordCount {
		return Image{}, ImageFileProblemVersion
	}
	for i := range image.ImageOperationsEnabled {
		image.ImageOperationsEnabled[i] = reader.uint64Read()
	}
	if mode := reader.uint32Read(); mode < uint32(output.ModeCount) {
		image.ImageOutputMode = output.Mode(mode)
	} else if !reader.imageFileReaderShort {
		return Image{}, ImageFileProblemVersion
	}
	if reader.imageFileReaderShort || len(reader.imageFileReaderBytes) != 0 {
		return Image{}, ImageFileProblemTruncated
	}
	return image, ImageFileProblemNone
}
