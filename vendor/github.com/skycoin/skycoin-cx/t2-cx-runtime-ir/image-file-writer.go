package ir

import (
	"encoding/binary"

	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// imageFileWriter writes the fields of an image file in order. Without
// bytes it only counts them.
type imageFileWriter struct {
	imageFileWriterBytes []byte
	imageFileWriterAt    int
}

func (writer *imageFileWriter) uint16Write(word uint16) {
	if writer.imageFileWriterBytes != nil {
		binary.LittleEndian.PutUint16(writer.imageFileWriterBytes[writer.imageFileWriterAt:], word)
	}
	writer.imageFileWriterAt += 2
}

func (writer *imageFileWriter) uint32Write(word uint32) {
	if writer.imageFileWriterBytes != nil {
		binary.LittleEndian.PutUint32(writer.imageFileWriterBytes[writer.imageFileWriterAt:], word)
	}
	writer.imageFileWriterAt += 4
}

func (writer *imageFileWriter) uint64Write(word uint64) {
	if writer.imageFileWriterBytes != nil {
		binary.LittleEndian.PutUint64(writer.imageFileWriterBytes[writer.imageFileWriterAt:], word)
	}
	writer.imageFileWriterAt += 8
}

func (writer *imageFileWriter) bytesWrite(bytes []byte) {
	writer.uint32Write(uint32(len(bytes)))
	if writer.imageFileWriterBytes != nil {
		copy(writer.imageFileWriterBytes[writer.imageFileWriterAt:], bytes)
	}
	writer.imageFileWriterAt += len(bytes)
}

func (writer *imageFileWriter) stringsWrite(strs []ImageNameText) {
	writer.uint32Write(uint32(len(strs)))
	for _, imageNameText := range strs {
		writer.uint32Write(uint32(len(imageNameText)))
		if writer.imageFileWriterBytes != nil {
			copy(writer.imageFileWriterBytes[writer.imageFileWriterAt:], imageNameText)
		}
		writer.imageFileWriterAt += len(imageNameText)
	}
}

func (writer *imageFileWriter) slotsWrite(slots []Slot) {
	writer.uint32Write(uint32(len(slots)))
	for _, slot := range slots {
		writer.uint32Write(slot.SlotOffset)
		writer.uint32Write(slot.SlotSizeBytes)
	}
}

// imageWrite writes every field of image.
func (writer *imageFileWriter) imageWrite(image *Image) {
	writer.imageWriteHead(image)
	writer.stringsWrite(image.ImageFileNames)
	writer.stringsWrite(image.ImageFuncNames)
	writer.imageWriteLocals(image)
	writer.stringsWrite(image.ImageLocalNames)
	writer.imageWriteTail(image)
}

// imageWriteHead writes the fields before the file names. With
// imageWriteLocals and imageWriteTail it writes every field but the name
// tables, so ImageStore writes those from its names without a string.
func (writer *imageFileWriter) imageWriteHead(image *Image) {
	if writer.imageFileWriterBytes != nil {
		copy(writer.imageFileWriterBytes, imageFileMagicBytes[:])
	}
	writer.imageFileWriterAt += len(imageFileMagicBytes)
	writer.uint32Write(ImageFileVersion)
	writer.uint32Write(uint32(OpcodeCount))
	writer.uint32Write(InstrSizeBytes)
	writer.uint32Write(uint32(len(image.ImageFuncs)))
	for i := range image.ImageFuncs {
		fn := &image.ImageFuncs[i]
		writer.uint32Write(uint32(len(fn.FuncCode)))
		for j := range fn.FuncCode {
			in := &fn.FuncCode[j]
			writer.uint16Write(uint16(in.InstrOpcode))
			writer.uint16Write(uint16(in.InstrMode))
			for _, operand := range [...]uint32{in.InstrA, in.InstrB, in.InstrC, in.InstrD, in.InstrN, in.InstrM, in.InstrAux} {
				writer.uint32Write(operand)
			}
		}
		writer.uint32Write(fn.FuncFrameSizeBytes)
		writer.slotsWrite(fn.FuncInputs)
		writer.slotsWrite(fn.FuncOutputs)
		for _, headerWord := range [...]uint32{fn.FuncLineFirst, fn.FuncLineCount, fn.FuncLocalFirst, fn.FuncLocalCount} {
			writer.uint32Write(headerWord)
		}
	}
	writer.bytesWrite(image.ImageData)
	for _, headerWord := range [...]uint32{image.ImageDataStart, image.ImageStackSizeBytes, image.ImageScratchSizeBytes} {
		writer.uint32Write(headerWord)
	}
	writer.bytesWrite(image.ImageText)
	writer.uint32Write(image.ImageEntryInit)
	writer.uint32Write(image.ImageEntryMain)
	writer.uint32Write(uint32(len(image.ImageLines)))
	for _, line := range image.ImageLines {
		writer.uint32Write(line.LinePc)
		writer.uint32Write(line.LineFile)
		writer.uint32Write(line.LineSourceIndex)
	}
}

// imageWriteLocals writes the variables, after the function names.
func (writer *imageFileWriter) imageWriteLocals(image *Image) {
	writer.uint32Write(uint32(len(image.ImageLocals)))
	for _, local := range image.ImageLocals {
		writer.uint32Write(local.LocalOffset)
		writer.uint32Write(local.LocalSizeBytes)
		writer.uint32Write(local.LocalName)
		writer.uint32Write(local.LocalTypeName)
		writer.uint32Write(uint32(int32(local.LocalType)))
	}
}

// imageWriteTail writes the fields after the variable names.
func (writer *imageFileWriter) imageWriteTail(image *Image) {
	writer.uint32Write(uint32(len(image.ImageReadOnly)))
	for _, span := range image.ImageReadOnly {
		writer.uint32Write(span.SpanStart)
		writer.uint32Write(span.SpanEnd)
	}
	writer.uint32Write(opcodetable.OpcodeSetWordCount)
	for _, word := range image.ImageOperationsEnabled {
		writer.uint64Write(word)
	}
	writer.uint32Write(uint32(image.ImageOutputMode))
}
