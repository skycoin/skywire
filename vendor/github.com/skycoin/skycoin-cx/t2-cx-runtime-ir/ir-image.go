package ir

import (
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-output"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// Image is a program ready to run. ImageFuncs is indexed like the compiler's
// function list, so a function id is the same in both. Memory is the stack,
// ImageStackSizeBytes bytes from 0, then ImageData at ImageDataStart, then
// ImageHeapSizeBytes bytes of heap, then ImageTypeTable, then
// ImageScratchSizeBytes bytes of scratch that only the machine sees. The scratch
// holds computed addresses and loaded values for one expression at a time.
// ImageText holds the constant bytes OpcodePrintText writes. An entry is a
// function id or ImageFuncNone. ImageFuncNames[i] names ImageFuncs[i].
// ImageReadOnly lists the literals of the data segment, sorted and apart,
// which no instruction writes.
type Image struct {
	ImageFuncs            []Func
	ImageData             []byte
	ImageDataStart        uint32
	ImageStackSizeBytes   uint32
	ImageScratchSizeBytes uint32
	ImageText             []byte
	ImageEntryInit        uint32
	ImageEntryMain        uint32
	ImageLines            []Line
	ImageFileNames        []ImageNameText
	ImageFuncNames        []ImageNameText
	ImageLocals           []Local
	ImageLocalNames       []ImageNameText
	ImageReadOnly         []Span

	// ImageHeapSizeBytes is the heap cap, the bytes after the data segment the heap
	// grows to, and 0 for an image that never allocates. ImageHeapSizeInit is
	// opcodetable.HeapSizeInit when it was lowered, the first heap size and the
	// floor a collection shrinks the heap to.
	ImageHeapSizeBytes uint32
	ImageHeapSizeInit  uint32
	// ImageTypeTable is the type table of the reflect library in an image with
	// a heap. The heap must start where the data segment ends, so the table
	// lies after it. In an image without a heap it ends the data segment.
	ImageTypeTable []byte

	// ImageOperationsEnabled holds the library opcodes the run may call, as
	// CXProgram.ProgramOperationsEnabled. The loader refuses an image that
	// uses one outside it, so no instruction checks it (decision D119).
	ImageOperationsEnabled opcodetable.OpcodeSet

	// ImageOutputMode is how the prints reach the terminal. The lowering
	// adds OpcodeOutputHandOff for it, and the runner picks the writer of it
	// before the run, so no print tests it (decision D142).
	ImageOutputMode output.Mode
}

// ImageDataEnd returns the first byte after the data segment, where the
// heap starts.
func ImageDataEnd(image *Image) uint32 {
	return image.ImageDataStart + uint32(len(image.ImageData))
}

// ImageTypeTableStart returns the first byte of ImageTypeTable, after the
// heap.
func ImageTypeTableStart(image *Image) uint32 {
	return ImageDataEnd(image) + image.ImageHeapSizeBytes
}

// ImageScratchStart returns the first byte of the scratch.
func ImageScratchStart(image *Image) uint32 {
	return ImageTypeTableStart(image) + uint32(len(image.ImageTypeTable))
}
