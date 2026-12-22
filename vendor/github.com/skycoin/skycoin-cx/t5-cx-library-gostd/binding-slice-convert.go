package gostd

import (
	"bytes"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// A CX []str and a CX [][]ui8 are slices of pointers, each element the
// address of a str object or of a []ui8 slice object, as os.Args is.

// sliceElementAddress returns the address of the element at index of the
// slice object at slice, whose elements are pointers.
func sliceElementAddress(slice valuetypes.Pointer, index int) valuetypes.Pointer {
	return slice + valuetypes.ObjectHeaderSizeBytes + opcodetable.SliceHeaderSizeBytes + valuetypes.IntToPtrCast(index)*valuetypes.PointerSizeBytes
}

// slicePointerCount returns the count of elements of the slice of pointers
// that input holds, and the address of its slice object.
func slicePointerCount(prgrm *ast.CXProgram, input *ast.CXValue) (valuetypes.Pointer, int) {
	slice := input.PtrGet(prgrm)
	return slice, len(ast.SliceElementsGet(prgrm, slice, valuetypes.PointerSizeBytes)) / int(valuetypes.PointerSizeBytes)
}

// sliceStrRead returns a copy of the texts of a CX []str input.
// VIOLATION STRHOT-464: B, a bound Go function takes its texts as Go strings, copied from program memory, #412.
func sliceStrRead(prgrm *ast.CXProgram, input *ast.CXValue) []string {
	slice, count := slicePointerCount(prgrm, input)
	texts := make([]string, count)
	for index := range texts {
		element := ast.CXValue{Offset: sliceElementAddress(slice, index)}
		texts[index] = string(element.StrBytesGet(prgrm))
	}
	return texts
}

// sliceStrWriteBack writes the texts that changed back into a CX []str
// input, as gosort.Strings sorts its slice.
// GCREACH: allocates a str object for each changed text, which adds to the
// GC pressure, see docs/GarbageCollector.md.
// VIOLATION STRHOT-465: B, a bound Go function gives its texts as Go strings, copied into program memory, #412.
func sliceStrWriteBack(prgrm *ast.CXProgram, input *ast.CXValue, texts []string) {
	slice, count := slicePointerCount(prgrm, input)
	for index := 0; index < count && index < len(texts); index++ {
		element := ast.CXValue{Offset: sliceElementAddress(slice, index)}
		if string(element.StrBytesGet(prgrm)) == texts[index] {
			continue
		}
		element.StrBytesSet(prgrm, []byte(texts[index]))
		if prgrm.RuntimeFaultRaised() {
			return
		}
	}
}

// sliceStrOutput writes a new CX []str holding texts to output.
// GCREACH: allocates the output slice and a str object for each text, which
// adds to the GC pressure, see docs/GarbageCollector.md.
// VIOLATION STRHOT-466: B, a bound Go function gives its texts as Go strings, copied into program memory, #412.
func sliceStrOutput(prgrm *ast.CXProgram, output *ast.CXValue, texts []string) {
	slice := ast.SliceResizeEx(prgrm, 0, valuetypes.IntToPtrCast(len(texts)), valuetypes.PointerSizeBytes)
	if prgrm.RuntimeFaultRaised() {
		return
	}
	for index, text := range texts {
		ast.StrBytesAllocateAt(prgrm, sliceElementAddress(slice, index), []byte(text), nil)
		if prgrm.RuntimeFaultRaised() {
			return
		}
	}
	output.PtrSet(prgrm, slice)
}

// sliceUI8SliceRead returns a copy of the byte slices of a CX [][]ui8 input.
func sliceUI8SliceRead(prgrm *ast.CXProgram, input *ast.CXValue) [][]byte {
	slice, count := slicePointerCount(prgrm, input)
	contents := make([][]byte, count)
	for index := range contents {
		element := ast.CXValue{Offset: sliceElementAddress(slice, index)}
		contents[index] = bytes.Clone(ast.SliceElementsGet(prgrm, element.PtrGet(prgrm), 1))
	}
	return contents
}

// sliceUI8SliceWriteBack writes the bytes of contents back into the byte
// slices of a CX [][]ui8 input, as the number slices are written back.
func sliceUI8SliceWriteBack(prgrm *ast.CXProgram, input *ast.CXValue, contents [][]byte) {
	slice, count := slicePointerCount(prgrm, input)
	for index := 0; index < count && index < len(contents); index++ {
		element := ast.CXValue{Offset: sliceElementAddress(slice, index)}
		copy(ast.SliceElementsGet(prgrm, element.PtrGet(prgrm), 1), contents[index])
	}
}

// sliceUI8SliceOutput writes a new CX [][]ui8 holding contents to output.
// GCREACH: allocates the output slice and a []ui8 for each element, which
// adds to the GC pressure, see docs/GarbageCollector.md.
func sliceUI8SliceOutput(prgrm *ast.CXProgram, output *ast.CXValue, contents [][]byte) {
	slice := ast.SliceResizeEx(prgrm, 0, valuetypes.IntToPtrCast(len(contents)), valuetypes.PointerSizeBytes)
	if prgrm.RuntimeFaultRaised() {
		return
	}
	for index, content := range contents {
		element := ast.SliceResizeEx(prgrm, 0, valuetypes.IntToPtrCast(len(content)), 1)
		if prgrm.RuntimeFaultRaised() {
			return
		}
		copy(ast.SliceElementsGet(prgrm, element, 1), content)
		valuetypes.PtrWrite(prgrm.Memory, sliceElementAddress(slice, index), element)
	}
	output.PtrSet(prgrm, slice)
}
