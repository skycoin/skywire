package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	gc "github.com/skycoin/skycoin-cx/t2-cx-runtime-gc"
)

// GCTypeCache holds the GCTypes of a program, built at its first collection.
type GCTypeCache struct {
	// GCTypeCacheStructs is the Type of each struct, nil for one that holds
	// no references.
	GCTypeCacheStructs map[*CXStruct]*gc.Type
	// GCTypeCacheFrames are the roots of the frame of each function.
	GCTypeCacheFrames map[*CXFunction]*GCFrameRoots
	// GCTypeCacheGlobals are the roots of the globals, built from
	// GCTypeCacheGlobalCount globals.
	GCTypeCacheGlobals     []gc.Root
	GCTypeCacheGlobalCount int
	// GCTypeCacheStrType is the Type of a str.
	GCTypeCacheStrType *gc.Type
	// GCTypeCacheFunctions is the number of functions whose roots
	// GarbageCollectorPrepare built.
	GCTypeCacheFunctions int
}

// GCFrameRoots are the roots of the frame of a function, built from
// GCFrameRootsCount entries of its ListOfSlots and ListOfPointers.
type GCFrameRoots struct {
	GCFrameRootsRoots []gc.Root
	GCFrameRootsCount int
}

// gcTypeCache returns the GCTypeCache of prgrm.
func gcTypeCache(prgrm *CXProgram) *GCTypeCache {
	if prgrm.Heap.Types == nil {
		prgrm.Heap.Types = &GCTypeCache{
			GCTypeCacheStructs: map[*CXStruct]*gc.Type{},
			GCTypeCacheFrames:  map[*CXFunction]*GCFrameRoots{},
			GCTypeCacheStrType: &gc.Type{TypeKind: gc.KindStr},
		}
	}
	return prgrm.Heap.Types
}

// CXArgumentGCDeclaration returns the declared type of the variable arg
// names, without the dereferences and indexing of an expression.
func CXArgumentGCDeclaration(arg *CXArgument) ([]int, valuetypes.Code, *CXStruct, []valuetypes.Pointer) {
	specs := arg.DeclarationSpecifiers
	for i, spec := range specs {
		if spec == opcodetable.DeclarationDeref || spec == opcodetable.DeclarationIndexing {
			specs = append([]int(nil), specs[:i]...)
			for _, spec := range arg.DeclarationSpecifiers[i+1:] {
				if spec != opcodetable.DeclarationDeref && spec != opcodetable.DeclarationIndexing {
					specs = append(specs, spec)
				}
			}
			break
		}
	}
	typ := arg.Type
	if typ == valuetypes.POINTER {
		typ = arg.PointerTargetType
	}
	return specs, typ, arg.StructType, arg.Lengths
}

// SignatureGCDeclaration returns the declared type of the value sig names.
func SignatureGCDeclaration(prgrm *CXProgram, sig *CXTypeSignature) ([]int, valuetypes.Code, *CXStruct, []valuetypes.Pointer) {
	array := func(specs []int) ([]int, valuetypes.Code, []valuetypes.Pointer) {
		details := prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta)
		for range details.Lengths {
			specs = append(specs, opcodetable.DeclarationArray)
		}
		return specs, valuetypes.Code(details.Meta), details.Lengths
	}
	switch sig.Type {
	case TypeCXArgumentDeprecate:
		return CXArgumentGCDeclaration(prgrm.CXArgGet(CXArgumentIndex(sig.Meta)))
	case TypeAtomic:
		return []int{opcodetable.DeclarationBasic}, valuetypes.Code(sig.Meta), nil, nil
	case TypePointerAtomic:
		return []int{opcodetable.DeclarationBasic, opcodetable.DeclarationPointer}, valuetypes.Code(sig.Meta), nil, nil
	case TypeArrayAtomic:
		specs, typ, lengths := array([]int{opcodetable.DeclarationBasic})
		return specs, typ, nil, lengths
	case TypePointerArrayAtomic:
		specs, typ, lengths := array([]int{opcodetable.DeclarationBasic})
		return append(specs, opcodetable.DeclarationPointer), typ, nil, lengths
	case TypeSliceAtomic, TypePointerSliceAtomic:
		// A slice atomic has one length per slice level, as [][]i32 has two.
		details := prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta)
		specs := []int{opcodetable.DeclarationBasic}
		for range max(len(details.Lengths), 1) {
			specs = append(specs, opcodetable.DeclarationSlice)
		}
		if sig.Type == TypePointerSliceAtomic {
			specs = append(specs, opcodetable.DeclarationPointer)
		}
		return specs, valuetypes.Code(details.Meta), nil, details.Lengths
	case TypeStruct:
		return []int{opcodetable.DeclarationStruct}, valuetypes.STRUCT, sig.StructTypeGet(prgrm), nil
	case TypePointerStruct:
		return []int{opcodetable.DeclarationStruct, opcodetable.DeclarationPointer}, valuetypes.STRUCT, sig.StructTypeGet(prgrm), nil
	}
	return nil, valuetypes.UNDEFINED, nil, nil
}

// GCTypeOf returns the Type of a value of declaration specifiers specs,
// innermost first, base type typ or struct strct, and the lengths of its
// arrays and slices, outermost first. A slice may or may not have a length.
func GCTypeOf(prgrm *CXProgram, specs []int, typ valuetypes.Code, strct *CXStruct, lengths []valuetypes.Pointer) *gc.Type {
	cache := gcTypeCache(prgrm)
	if len(specs) == 0 {
		return cache.gcBaseType(prgrm, typ, strct)
	}
	inner := specs[:len(specs)-1]
	switch specs[len(specs)-1] {
	case opcodetable.DeclarationPointer:
		return gcTypeAdd(prgrm, &gc.Type{TypeKind: gc.KindPointer, TypeElement: GCTypeOf(prgrm, inner, typ, strct, lengths)})
	case opcodetable.DeclarationSlice:
		if len(lengths) > gcArrayCount(inner) {
			lengths = lengths[1:]
		}
		slice := &gc.Type{TypeKind: gc.KindSlice, TypeElement: GCTypeOf(prgrm, inner, typ, strct, lengths)}
		if slice.TypeElement != nil {
			slice.TypeElementSizeBytes = gcValueSize(prgrm, inner, typ, strct, lengths)
		}
		return gcTypeAdd(prgrm, slice)
	case opcodetable.DeclarationArray:
		if len(lengths) == 0 || lengths[0] == 0 {
			return nil
		}
		elem := GCTypeOf(prgrm, inner, typ, strct, lengths[1:])
		if elem == nil {
			return nil
		}
		return &gc.Type{TypeKind: gc.KindArray, TypeElement: elem, TypeElementCount: lengths[0], TypeElementSizeBytes: gcValueSize(prgrm, inner, typ, strct, lengths[1:])}
	case opcodetable.DeclarationBasic, opcodetable.DeclarationStruct:
		return cache.gcBaseType(prgrm, typ, strct)
	}
	return nil
}

// gcBaseType returns the Type of a struct or basic value.
func (cache *GCTypeCache) gcBaseType(prgrm *CXProgram, typ valuetypes.Code, strct *CXStruct) *gc.Type {
	if strct == nil {
		if typ == valuetypes.STR {
			return cache.GCTypeCacheStrType
		}
		return nil
	}
	if t, found := cache.GCTypeCacheStructs[strct]; found {
		return t
	}
	// A pointer or slice back to strct takes t before its fields are known.
	t := &gc.Type{TypeKind: gc.KindStruct}
	cache.GCTypeCacheStructs[strct] = t
	for fieldIndex, fieldIdx := range strct.Fields {
		specs, typ, fieldStruct, lengths := SignatureGCDeclaration(prgrm, prgrm.CXTypeSignatureFromArrayGet(fieldIdx))
		if field := GCTypeOf(prgrm, specs, typ, fieldStruct, lengths); field != nil {
			t.TypeFields = append(t.TypeFields, gc.TypeField{TypeFieldOffset: StructFieldOffset(prgrm, strct, fieldIndex), TypeFieldType: field})
		}
	}
	if len(t.TypeFields) == 0 {
		cache.GCTypeCacheStructs[strct] = nil
		return nil
	}
	return t
}

// gcArrayCount returns how many arrays specs has.
func gcArrayCount(specs []int) int {
	var count int
	for _, spec := range specs {
		if spec == opcodetable.DeclarationArray {
			count++
		}
	}
	return count
}

// gcValueSize returns the size of a value, as GCTypeOf reads its type.
func gcValueSize(prgrm *CXProgram, specs []int, typ valuetypes.Code, strct *CXStruct, lengths []valuetypes.Pointer) valuetypes.Pointer {
	if len(specs) == 0 {
		specs = []int{opcodetable.DeclarationBasic}
	}
	switch specs[len(specs)-1] {
	case opcodetable.DeclarationPointer, opcodetable.DeclarationSlice:
		return valuetypes.PointerSizeBytes
	case opcodetable.DeclarationArray:
		if len(lengths) == 0 {
			return 0
		}
		return lengths[0] * gcValueSize(prgrm, specs[:len(specs)-1], typ, strct, lengths[1:])
	}
	if strct != nil {
		return strct.StructSizeGet(prgrm)
	}
	return typ.Size()
}

// gcFrameRoots returns the roots of the frame of fn. GarbageCollectorPrepare
// builds them before the run, so a collection builds them only for a
// function the affordance opcodes changed, a boundary.
func gcFrameRoots(prgrm *CXProgram, fn *CXFunction) []gc.Root {
	cache := gcTypeCache(prgrm)
	count := len(fn.ListOfSlots) + len(fn.ListOfPointers)
	if frame := cache.GCTypeCacheFrames[fn]; frame != nil && frame.GCFrameRootsCount == count {
		return frame.GCFrameRootsRoots
	}
	frame := &GCFrameRoots{GCFrameRootsCount: count}
	add := func(offset, inner valuetypes.Pointer, t *gc.Type) {
		if t != nil {
			frame.GCFrameRootsRoots = append(frame.GCFrameRootsRoots, gc.Root{RootOffset: offset, RootInner: inner, RootType: t})
		}
	}
	for _, slot := range fn.ListOfSlots {
		add(slot.CXFunctionSlotOffset, 0, GCTypeOf(prgrm, slot.CXFunctionSlotSpecifiers, slot.CXFunctionSlotType, slot.CXFunctionSlotStruct, slot.CXFunctionSlotLengths))
	}
	for _, ptr := range fn.ListOfPointers {
		switch {
		case ptr.PointerTyped():
			specs, typ, strct, lengths := CXArgumentGCDeclaration(ptr)
			add(ptr.Offset, 0, GCTypeOf(prgrm, specs, typ, strct, lengths))
		case len(ptr.Fields) == 1:
			// A pointer field of a struct local, as s.p.
			fld := prgrm.CXArgFromArrayGet(ptr.Fields[0])
			if fld.PointerTyped() {
				specs, typ, strct, lengths := CXArgumentGCDeclaration(fld)
				add(ptr.Offset, fld.Offset, GCTypeOf(prgrm, specs, typ, strct, lengths))
			}
		}
	}
	cache.GCTypeCacheFrames[fn] = frame
	return frame.GCFrameRootsRoots
}

// gcGlobalRoots returns the roots of the globals of prgrm, at their
// addresses. GarbageCollectorPrepare builds them before the run.
func gcGlobalRoots(prgrm *CXProgram) []gc.Root {
	cache := gcTypeCache(prgrm)
	var count int
	for _, pkgIdx := range prgrm.Packages {
		pkg, err := prgrm.PackageFromArrayGet(pkgIdx)
		if err != nil {
			panic(err)
		}
		count += len(pkg.Globals.Fields)
	}
	if count == cache.GCTypeCacheGlobalCount && cache.GCTypeCacheGlobals != nil {
		return cache.GCTypeCacheGlobals
	}
	roots := []gc.Root{}
	for _, pkgIdx := range prgrm.Packages {
		pkg, err := prgrm.PackageFromArrayGet(pkgIdx)
		if err != nil {
			panic(err)
		}
		for _, glblFldIdx := range pkg.Globals.Fields {
			sig := prgrm.CXTypeSignatureFromArrayGet(glblFldIdx)
			offset := sig.Offset
			if sig.Type == TypeCXArgumentDeprecate {
				offset = prgrm.CXArgGet(CXArgumentIndex(sig.Meta)).Offset
			}
			specs, typ, strct, lengths := SignatureGCDeclaration(prgrm, sig)
			if t := GCTypeOf(prgrm, specs, typ, strct, lengths); t != nil {
				roots = append(roots, gc.Root{RootOffset: offset, RootType: t})
			}
		}
	}
	cache.GCTypeCacheGlobals, cache.GCTypeCacheGlobalCount = roots, count
	return roots
}

// gcTypeAdd gives the pointer or slice type t its index in the collector
// scratch when it refers to anything, and returns it.
func gcTypeAdd(prgrm *CXProgram, t *gc.Type) *gc.Type {
	if t.TypeElement != nil {
		gc.StateTypeAdd(&prgrm.Heap.Collector, t)
	}
	return t
}
