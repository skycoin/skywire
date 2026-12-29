package ast

import (
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// Printing appends to the format buffer of the program and builds no Go
// string, so printf and sprintf of %v allocate nothing (#407, VMALLOC-015).

// printSpecifiersMax is the number of declaration specifiers appendArgValueAt
// keeps on its stack.
const printSpecifiersMax = 16

// printValueInvalid is printed for a value that would be read outside program
// memory, such as a local the call stack prints before its declaration ran.
const printValueInvalid = "<invalid address>"

// printMemoryFits reports whether sizeBytes bytes at addr are inside memory.
func printMemoryFits(memory []byte, addr, sizeBytes valuetypes.Pointer) bool {
	memorySizeBytes := valuetypes.IntToPtrCast(len(memory))
	return addr <= memorySizeBytes && sizeBytes <= memorySizeBytes-addr
}

// appendPointerAt appends the pointer stored at addr as appendPointer does.
func appendPointerAt(dst []byte, memory []byte, addr valuetypes.Pointer) []byte {
	if !printMemoryFits(memory, addr, valuetypes.PointerSizeBytes) {
		return append(dst, printValueInvalid...)
	}
	return appendPointer(dst, valuetypes.PtrRead(memory, addr))
}

// appendStrAt appends the str whose pointer is at addr. A nil str is empty,
// and a pointer to no whole object in memory prints printValueInvalid.
func appendStrAt(dst []byte, memory []byte, addr valuetypes.Pointer) []byte {
	obj := valuetypes.PtrRead(memory, addr)
	if obj == 0 {
		return dst
	}
	if !printMemoryFits(memory, obj, valuetypes.ObjectHeaderSizeBytes) {
		return append(dst, printValueInvalid...)
	}
	objectSizeBytes := valuetypes.ObjectSizeRead(memory, obj)
	if objectSizeBytes < valuetypes.ObjectHeaderSizeBytes || !printMemoryFits(memory, obj, objectSizeBytes) {
		return append(dst, printValueInvalid...)
	}
	return append(dst, memory[obj+valuetypes.ObjectHeaderSizeBytes:obj+objectSizeBytes]...)
}

// appendValueAt appends the value of type typ with dimensions dims at addr. A
// zero dimension is a slice, which holds a pointer to its object. The
// elements of a multi dimensional collection are separated by spaces.
func appendValueAt(dst []byte, prgrm *CXProgram, addr valuetypes.Pointer, typ valuetypes.Code, elementSizeBytes valuetypes.Pointer, structType *CXStruct, dims []valuetypes.Pointer, spaced bool) []byte {
	if len(dims) == 0 {
		if typ == valuetypes.POINTER {
			return appendPointerAt(dst, prgrm.Memory, addr)
		}
		if structType != nil {
			return appendStructAt(dst, prgrm, addr, structType)
		}
		return appendAtomic(dst, prgrm.Memory, typ, addr)
	}

	stride := elementSizeBytes
	for i := len(dims) - 1; i > 0; i-- {
		if dims[i] == 0 {
			stride = valuetypes.PointerSizeBytes
		} else {
			stride *= dims[i]
		}
	}

	n := dims[0]
	if n == 0 {
		if !printMemoryFits(prgrm.Memory, addr, valuetypes.PointerSizeBytes) {
			return append(dst, printValueInvalid...)
		}
		sliceOffset := valuetypes.PtrRead(prgrm.Memory, addr)
		addr = sliceOffset + valuetypes.ObjectHeaderSizeBytes + opcodetable.SliceHeaderSizeBytes
		if sliceOffset != 0 {
			if !printMemoryFits(prgrm.Memory, sliceOffset, valuetypes.ObjectHeaderSizeBytes+opcodetable.SliceHeaderSizeBytes) {
				return append(dst, printValueInvalid...)
			}
			n = SliceLenGet(prgrm, sliceOffset)
		}
	}
	if n > 0 && stride > 0 && (!printMemoryFits(prgrm.Memory, addr, 0) || n > (valuetypes.IntToPtrCast(len(prgrm.Memory))-addr)/stride) {
		return append(dst, printValueInvalid...)
	}
	dst = append(dst, '[')
	for c := valuetypes.Pointer(0); c < n; c++ {
		if c > 0 {
			if spaced {
				dst = append(dst, ' ')
			} else {
				dst = append(dst, ',', ' ')
			}
		}
		dst = appendValueAt(dst, prgrm, addr+c*stride, typ, elementSizeBytes, structType, dims[1:], spaced)
	}
	return append(dst, ']')
}

// appendStructAt appends the fields of the struct instance at addr as
// {name: value, ...}.
func appendStructAt(dst []byte, prgrm *CXProgram, addr valuetypes.Pointer, strct *CXStruct) []byte {
	dst = append(dst, '{')
	off := valuetypes.Pointer(0)
	for c, fldIdx := range strct.Fields {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0487.
		fld := prgrm.CXTypeSignatureFromArrayGet(fldIdx)
		if c > 0 {
			dst = append(dst, ',', ' ')
		}
		dst = append(dst, prgrm.CXProgramNameBytes(fld.NameGid)...)
		dst = append(dst, ':', ' ')
		dst = appendTypeSignatureAt(dst, prgrm, addr+off, fld)
		off += fld.SizeGet(prgrm, false)
	}
	return append(dst, '}')
}

// appendTypeSignatureAt appends the value of the struct field typeSig at addr.
func appendTypeSignatureAt(dst []byte, prgrm *CXProgram, addr valuetypes.Pointer, typeSig *CXTypeSignature) []byte {
	switch typeSig.Type {
	case TypeAtomic:
		return appendAtomic(dst, prgrm.Memory, valuetypes.Code(typeSig.Meta), addr)
	case TypeArrayAtomic, TypeSliceAtomic:
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0488.
		arr := prgrm.CXTypeSignatureArrayFromArrayGet(typeSig.Meta)
		eltType := valuetypes.Code(arr.Meta)
		return appendValueAt(dst, prgrm, addr, eltType, eltType.Size(), nil, arr.Lengths, len(arr.Lengths) > 1)
	case TypeStruct:
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S0490.
		return appendStructAt(dst, prgrm, addr, prgrm.CXTypeSignatureStructFromArrayGet(typeSig.Meta).StructType)
	case TypeCXArgumentDeprecate:
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0491.
		return appendArgValueAt(dst, prgrm, addr, prgrm.CXArgFromArrayGet(CXArgumentIndex(typeSig.Meta)))
	}
	// Pointers print their address.
	return appendPointerAt(dst, prgrm.Memory, addr)
}

// appendAddress appends p in hexadecimal with 0x, as fmt prints %#x.
func appendAddress(dst []byte, p valuetypes.Pointer) []byte {
	return strconv.AppendUint(append(dst, '0', 'x'), uint64(p), 16)
}

// appendPointer appends the pointer p as Go prints it, its address, or <nil>
// when it is nil.
func appendPointer(dst []byte, p valuetypes.Pointer) []byte {
	if p == 0 {
		return append(dst, '<', 'n', 'i', 'l', '>')
	}
	return appendAddress(dst, p)
}

// appendStructPointerAt appends the pointer to a struct strct stored at addr
// as Go prints a pointer to a struct that it is given, &{...}, or <nil>.
func appendStructPointerAt(dst []byte, prgrm *CXProgram, addr valuetypes.Pointer, strct *CXStruct) []byte {
	if !printMemoryFits(prgrm.Memory, addr, valuetypes.PointerSizeBytes) {
		return append(dst, printValueInvalid...)
	}
	p := valuetypes.PtrRead(prgrm.Memory, addr)
	if p == 0 || strct == nil {
		return appendPointer(dst, p)
	}
	if p >= prgrm.Heap.StartsAt {
		p += valuetypes.ObjectHeaderSizeBytes
	}
	if !printMemoryFits(prgrm.Memory, p, strct.StructSizeGet(prgrm)) {
		return append(dst, printValueInvalid...)
	}
	return appendStructAt(append(dst, '&'), prgrm, p, strct)
}

// printSpecifiers appends to specs the specifiers of the value elt reads,
// without those its dereferences and indexes remove.
func printSpecifiers(elt *CXArgument, specs []int) []int {
	for _, spec := range elt.DeclarationSpecifiers {
		switch spec {
		case opcodetable.DeclarationDeref, opcodetable.DeclarationIndexing:
			if len(specs) > 0 {
				specs = specs[:len(specs)-1]
			}
		default:
			specs = append(specs, spec)
		}
	}
	return specs
}

// appendAtomic appends the value of the atomic type typ at offset in memory
// as fmt prints it with %v. Other types append nothing.
func appendAtomic(dst []byte, memory []byte, typ valuetypes.Code, offset valuetypes.Pointer) []byte {
	switch typ {
	case valuetypes.BOOL, valuetypes.STR, valuetypes.I8, valuetypes.I16, valuetypes.I32, valuetypes.I64, valuetypes.UI8, valuetypes.UI16, valuetypes.UI32, valuetypes.UI64, valuetypes.F32, valuetypes.F64:
		if !printMemoryFits(memory, offset, typ.Size()) {
			return append(dst, printValueInvalid...)
		}
	}
	switch typ {
	case valuetypes.BOOL:
		return strconv.AppendBool(dst, valuetypes.BoolRead(memory, offset))
	case valuetypes.STR:
		return appendStrAt(dst, memory, offset)
	case valuetypes.I8:
		return strconv.AppendInt(dst, int64(valuetypes.I8Read(memory, offset)), 10)
	case valuetypes.I16:
		return strconv.AppendInt(dst, int64(valuetypes.I16Read(memory, offset)), 10)
	case valuetypes.I32:
		return strconv.AppendInt(dst, int64(valuetypes.I32Read(memory, offset)), 10)
	case valuetypes.I64:
		return strconv.AppendInt(dst, valuetypes.I64Read(memory, offset), 10)
	case valuetypes.UI8:
		return strconv.AppendUint(dst, uint64(valuetypes.UI8Read(memory, offset)), 10)
	case valuetypes.UI16:
		return strconv.AppendUint(dst, uint64(valuetypes.UI16Read(memory, offset)), 10)
	case valuetypes.UI32:
		return strconv.AppendUint(dst, uint64(valuetypes.UI32Read(memory, offset)), 10)
	case valuetypes.UI64:
		return strconv.AppendUint(dst, valuetypes.UI64Read(memory, offset), 10)
	case valuetypes.F32:
		return strconv.AppendFloat(dst, float64(valuetypes.F32Read(memory, offset)), 'g', -1, 32)
	case valuetypes.F64:
		return strconv.AppendFloat(dst, valuetypes.F64Read(memory, offset), 'g', -1, 64)
	}
	return dst
}

// appendArgValueAt appends the value that elt, the last element of an
// argument's field path, names at addr after its indexes and dereferences.
func appendArgValueAt(dst []byte, prgrm *CXProgram, addr valuetypes.Pointer, elt *CXArgument) []byte {
	typ := elt.Type
	if elt.PointerTyped() {
		for _, op := range elt.DereferenceOperations {
			if op == opcodetable.DerefPointer {
				typ = elt.PointerTargetType
				break
			}
		}
	}
	dims := elt.Lengths
	if len(elt.Indexes) <= len(dims) {
		dims = dims[len(elt.Indexes):]
	}
	var specsStack [printSpecifiersMax]int
	specs := printSpecifiers(elt, specsStack[:0])
	if direct, behind := elt.DirectDimensions(); behind && len(elt.Indexes) <= direct {
		// The elements of [N]*[M]T are pointers.
		dims = elt.Lengths[len(elt.Indexes):direct]
		return appendValueAt(dst, prgrm, addr, valuetypes.POINTER, valuetypes.PointerSizeBytes, nil, dims, len(dims) > 1)
	}
	if len(specs) > 1 && specs[1] == opcodetable.DeclarationPointer && (len(dims) > 0 || len(specs) == 2) {
		if len(dims) == 0 && elt.StructType != nil {
			return appendStructPointerAt(dst, prgrm, addr, elt.StructType)
		}
		// A pointer, or an array or slice of pointers, prints addresses.
		return appendValueAt(dst, prgrm, addr, valuetypes.POINTER, valuetypes.PointerSizeBytes, nil, dims, len(dims) > 1)
	}
	if len(dims) == 0 && len(specs) > 2 && specs[len(specs)-1] == opcodetable.DeclarationPointer {
		return appendPointerAt(dst, prgrm.Memory, addr)
	}
	return appendValueAt(dst, prgrm, addr, typ, elt.SizeBytes, elt.StructType, dims, len(dims) > 1)
}

// PrintableValueAppend appends the value of argTypeSig in the frame at fp to
// dst as printf prints it with %v.
func PrintableValueAppend(dst []byte, prgrm *CXProgram, fp valuetypes.Pointer, argTypeSig *CXTypeSignature) []byte {
	switch argTypeSig.Type {
	case TypeCXArgumentDeprecate:
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0493.
		arg := prgrm.CXArgFromArrayGet(CXArgumentIndex(argTypeSig.Meta))
		elt := arg.AssignmentElementGet(prgrm)
		addr := FinalOffsetGet(prgrm, fp, nil, argTypeSig)
		if arg.PassBy == opcodetable.PassByReference {
			// &v prints the address of v, or &{...} for a struct.
			if elt.StructType != nil && len(elt.Lengths) <= len(elt.Indexes) {
				return appendStructAt(append(dst, '&'), prgrm, addr, elt.StructType)
			}
			return appendAddress(dst, addr)
		}
		return appendArgValueAt(dst, prgrm, addr, elt)
	case TypeAtomic:
		if argTypeSig.PassBy == opcodetable.PassByReference {
			return appendAddress(dst, FinalOffsetGet(prgrm, fp, nil, argTypeSig))
		}
		return appendAtomic(dst, prgrm.Memory, valuetypes.Code(argTypeSig.Meta), FinalOffsetGet(prgrm, fp, nil, argTypeSig))
	case TypePointerAtomic:
		if argTypeSig.Deref {
			return appendAtomic(dst, prgrm.Memory, valuetypes.Code(argTypeSig.Meta), FinalOffsetGet(prgrm, fp, nil, argTypeSig))
		}
		return appendPointerAt(dst, prgrm.Memory, FinalOffsetGet(prgrm, fp, nil, argTypeSig))
	case TypeArrayAtomic, TypePointerArrayAtomic, TypeSliceAtomic, TypePointerSliceAtomic:
		// OBJMODEL: state.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0494.
		arr := prgrm.CXTypeSignatureArrayFromArrayGet(argTypeSig.Meta)
		eltType := valuetypes.Code(arr.Meta)
		dims := arr.Lengths
		if len(arr.Indexes) <= len(dims) {
			dims = dims[len(arr.Indexes):]
		}
		addr := FinalOffsetGet(prgrm, fp, nil, argTypeSig)
		pointer := argTypeSig.Type == TypePointerArrayAtomic || argTypeSig.Type == TypePointerSliceAtomic
		if pointer && !argTypeSig.Deref {
			return appendPointerAt(dst, prgrm.Memory, addr)
		}
		return appendValueAt(dst, prgrm, addr, eltType, eltType.Size(), nil, dims, len(dims) > 1)
	case TypeStruct, TypePointerStruct:
		// OBJMODEL: state.CXTypeSignatureStructMng.CXTypeSignatureStructGet(gid), phase 5 #322.
		// Now an arena getter, site S0496.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(argTypeSig.Meta)
		addr := FinalOffsetGet(prgrm, fp, nil, argTypeSig)
		if argTypeSig.Type == TypePointerStruct && !argTypeSig.Deref && len(structDetails.Fields) == 0 {
			return appendStructPointerAt(dst, prgrm, addr, structDetails.StructType)
		}
		if argTypeSig.Type == TypeStruct && argTypeSig.PassBy == opcodetable.PassByReference && len(structDetails.Fields) == 0 {
			return appendStructAt(append(dst, '&'), prgrm, addr, structDetails.StructType)
		}
		if n := len(structDetails.Fields); n > 0 {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0497.
			return appendArgValueAt(dst, prgrm, addr, prgrm.CXArgFromArrayGet(structDetails.Fields[n-1]))
		}
		return appendStructAt(dst, prgrm, addr, structDetails.StructType)
	}
	prgrm.RunInvariantTypeReport()
	return dst
}
