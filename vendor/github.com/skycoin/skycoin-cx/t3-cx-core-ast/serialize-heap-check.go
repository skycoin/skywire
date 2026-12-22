package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	gc "github.com/skycoin/skycoin-cx/t2-cx-runtime-gc"
)

// deserializeHeapCheck fails decoder when the heap objects of the loaded
// prgrm do not follow each other up to the heap pointer, or when a str, a
// slice or a pointer the globals reach leads outside memory. The run reads
// them without a check, so only a damaged image or state gets here.
// GCREACH: walks the global roots and restores the collector types,
// see docs/GarbageCollector.md.
func deserializeHeapCheck(prgrm *CXProgram, decoder *serializeDecoder) {
	check := serializeHeapCheck{memory: prgrm.Memory, decoder: decoder, visited: map[valuetypes.Pointer]bool{}}
	check.objectsCheck(prgrm.Heap.StartsAt, prgrm.Heap.Pointer)
	if decoder.serializeDecoderError != nil {
		return
	}
	// RunPrepare may swap in a reserved collector, see memoryReserveTake, so
	// cached types must not outlive the check and keep a stale TypeIndex.
	types, collectorTypes := prgrm.Heap.Types, len(prgrm.Heap.Collector.StateTypes)
	for _, root := range gcGlobalRoots(prgrm) {
		check.valueCheck(root.RootOffset, root.RootType)
	}
	prgrm.Heap.Types = types
	clear(prgrm.Heap.Collector.StateTypes[collectorTypes:])
	prgrm.Heap.Collector.StateTypes = prgrm.Heap.Collector.StateTypes[:collectorTypes]
}

// serializeHeapCheck holds the memory deserializeHeapCheck walks, the
// reference slots it read and the decoder it fails.
type serializeHeapCheck struct {
	memory  []byte
	decoder *serializeDecoder
	visited map[valuetypes.Pointer]bool
}

func (check *serializeHeapCheck) fail(address valuetypes.Pointer) {
	if check.decoder.serializeDecoderError == nil {
		check.decoder.serializeDecoderFailWith(serializeFailureHeapReference, uint64(address), len(check.memory))
	}
}

// fits is true when sizeBytes bytes at address are inside memory.
func (check *serializeHeapCheck) fits(address valuetypes.Pointer, sizeBytes valuetypes.Pointer) bool {
	return uint64(address)+uint64(sizeBytes) <= uint64(len(check.memory))
}

// objectsCheck walks the heap objects from the first one to the heap
// pointer, as the collector does, each a header and its size. An empty
// heap may end past memory, as a program compiled with no heap does.
func (check *serializeHeapCheck) objectsCheck(heapStartsAt valuetypes.Pointer, heapPointer valuetypes.Pointer) {
	end := min(uint64(heapStartsAt)+uint64(heapPointer), uint64(len(check.memory)))
	for address := uint64(heapStartsAt) + uint64(opcodetable.NullHeapAddressOffset); address < end; {
		if address+uint64(valuetypes.ObjectHeaderSizeBytes) > end {
			check.fail(valuetypes.Pointer(address))
			return
		}
		objectSizeBytes := uint64(valuetypes.ObjectSizeRead(check.memory, valuetypes.Pointer(address)))
		if objectSizeBytes == 0 {
			return
		}
		if objectSizeBytes < uint64(valuetypes.ObjectHeaderSizeBytes) || address+objectSizeBytes > end {
			check.fail(valuetypes.Pointer(address))
			return
		}
		address += objectSizeBytes
	}
}

// valueCheck checks the references of the value of Type t at address.
func (check *serializeHeapCheck) valueCheck(address valuetypes.Pointer, t *gc.Type) {
	if t == nil || check.decoder.serializeDecoderError != nil {
		return
	}
	switch t.TypeKind {
	case gc.KindPointer, gc.KindSlice, gc.KindStr:
		check.referenceCheck(address, t)
	case gc.KindArray:
		for i := valuetypes.Pointer(0); i < t.TypeElementCount; i++ {
			check.valueCheck(address+i*t.TypeElementSizeBytes, t.TypeElement)
		}
	case gc.KindStruct:
		for _, field := range t.TypeFields {
			check.valueCheck(address+field.TypeFieldOffset, field.TypeFieldType)
		}
	}
}

// referenceCheck checks the pointer, slice or str at slot and what it
// leads to. Nil is 0, and a slot read before is not read again.
func (check *serializeHeapCheck) referenceCheck(slot valuetypes.Pointer, t *gc.Type) {
	if !check.fits(slot, valuetypes.PointerSizeBytes) {
		check.fail(slot)
		return
	}
	if check.visited[slot] {
		return
	}
	check.visited[slot] = true
	pointer := valuetypes.PtrRead(check.memory, slot)
	if pointer == 0 {
		return
	}
	if t.TypeKind == gc.KindPointer {
		if !check.fits(pointer, valuetypes.ObjectHeaderSizeBytes) {
			check.fail(slot)
			return
		}
		check.valueCheck(pointer+valuetypes.ObjectHeaderSizeBytes, t.TypeElement)
		return
	}
	if !check.fits(pointer, valuetypes.ObjectHeaderSizeBytes) {
		check.fail(slot)
		return
	}
	objectSizeBytes := valuetypes.ObjectSizeRead(check.memory, pointer)
	if objectSizeBytes < valuetypes.ObjectHeaderSizeBytes || !check.fits(pointer, objectSizeBytes) {
		check.fail(slot)
		return
	}
	if t.TypeKind == gc.KindStr {
		return
	}
	// A slice object is its header, the capacity and length, and the
	// elements, see SliceResizeEx.
	elements := pointer + valuetypes.ObjectHeaderSizeBytes + opcodetable.SliceHeaderSizeBytes
	if elements > pointer+objectSizeBytes {
		check.fail(slot)
		return
	}
	capacityCount := valuetypes.PtrRead(check.memory, pointer+valuetypes.ObjectHeaderSizeBytes)
	elementCount := valuetypes.PtrRead(check.memory, pointer+valuetypes.ObjectHeaderSizeBytes+valuetypes.PointerSizeBytes)
	if elementCount > capacityCount || uint64(capacityCount)*uint64(t.TypeElementSizeBytes) > uint64(pointer+objectSizeBytes-elements) {
		check.fail(slot)
		return
	}
	if t.TypeElement == nil {
		return
	}
	for i := valuetypes.Pointer(0); i < elementCount; i++ {
		check.valueCheck(elements+i*t.TypeElementSizeBytes, t.TypeElement)
	}
}
