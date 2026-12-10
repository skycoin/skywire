package ast

import (
	"cmp"
	"encoding/binary"
	"slices"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// AffordanceKind is what an aff value selects, the first i32 of the value.
// The zero value selects the whole program, as #{} does. See "Affordances"
// in docs/IR.md.
type AffordanceKind int32

const (
	AffordanceKindProgram AffordanceKind = iota
	// AffordanceKindMemory is mem(data), mem(stack) or mem(heap),
	// AffordanceValueTarget holds the AffordanceMemory.
	AffordanceKindMemory
	AffordanceKindPackage
	AffordanceKindFunction
	AffordanceKindStruct
	// AffordanceKindGlobal and AffordanceKindLocal are var(name), a global
	// or a variable of AffordanceValueTarget, the function.
	AffordanceKindGlobal
	AffordanceKindLocal
	AffordanceKindCount
)

// AffordanceMemory is the segment mem(...) selects.
type AffordanceMemory int32

const (
	AffordanceMemoryData AffordanceMemory = iota
	AffordanceMemoryStack
	AffordanceMemoryHeap
	AffordanceMemoryCount
)

// AffordanceMemoryNames spells each AffordanceMemory as mem(...) takes it.
// Read only.
// AffordanceMemoryName is the name of a memory segment in a mem clause, as CX
// source spells it.
type AffordanceMemoryName string

var AffordanceMemoryNames = [AffordanceMemoryCount]AffordanceMemoryName{"data", "stack", "heap"}

// AffordanceValue is an aff value, types.AffSize bytes of program memory,
// four little endian i32 in field order. Indexes are -1 when unused.
type AffordanceValue struct {
	AffordanceValueKind     AffordanceKind
	AffordanceValuePackage  CXPackageIndex
	AffordanceValueTarget   int32
	AffordanceValueVariable CXTypeSignatureIndex
}

// AffordanceValueWrite writes value at offset of memory.
func AffordanceValueWrite(memory []byte, offset valuetypes.Pointer, affordance AffordanceValue) {
	valuetypes.I32Write(memory, offset, int32(affordance.AffordanceValueKind))
	valuetypes.I32Write(memory, offset+4, int32(affordance.AffordanceValuePackage))
	valuetypes.I32Write(memory, offset+8, affordance.AffordanceValueTarget)
	valuetypes.I32Write(memory, offset+12, int32(affordance.AffordanceValueVariable))
}

// AffordanceValueRead reads the aff value at offset of memory.
func AffordanceValueRead(memory []byte, offset valuetypes.Pointer) AffordanceValue {
	return AffordanceValue{
		AffordanceValueKind:     AffordanceKind(valuetypes.I32Read(memory, offset)),
		AffordanceValuePackage:  CXPackageIndex(valuetypes.I32Read(memory, offset+4)),
		AffordanceValueTarget:   valuetypes.I32Read(memory, offset+8),
		AffordanceValueVariable: CXTypeSignatureIndex(valuetypes.I32Read(memory, offset+12)),
	}
}

// AffordanceClause names a clause of an aff literal.
type AffordanceClause int32

const (
	AffordanceClauseMemory AffordanceClause = iota
	AffordanceClausePackage
	AffordanceClauseFunction
	AffordanceClauseVariable
	AffordanceClauseStruct
	AffordanceClauseCount
)

// AffordanceClauseNames spells each AffordanceClause. Read only.
// AffordanceClauseName is the keyword of an affordance clause, as CX source
// spells it.
type AffordanceClauseName string

var AffordanceClauseNames = [AffordanceClauseCount]AffordanceClauseName{"mem", "pkg", "fn", "var", "strct"}

// AffordanceClauseArgument is the name in the parentheses of one clause and
// where the clause starts. A clause the literal leaves out has StringGidNil.
type AffordanceClauseArgument struct {
	AffordanceClauseArgumentName   stringpool.StringGid
	AffordanceClauseArgumentLine   int
	AffordanceClauseArgumentColumn int
}

// AffordanceLiteral is an aff literal whose value the compiler writes once
// every function body is compiled, at AffordanceLiteralOffset of the data
// segment, so that var can name a variable declared after the literal.
type AffordanceLiteral struct {
	AffordanceLiteralOffset    valuetypes.Pointer
	AffordanceLiteralPackage   CXPackageIndex
	AffordanceLiteralFile      SourceFileGid
	AffordanceLiteralClauses   [AffordanceClauseCount]AffordanceClauseArgument
	AffordanceLiteralFirstLine int
}

// CXProgramAffordanceLiteralAdd records literal for
// CXProgramAffordanceLiteralsTake.
func (prgrm *CXProgram) CXProgramAffordanceLiteralAdd(literal AffordanceLiteral) {
	prgrm.CxIrState.CxIrStateAffordanceLiterals = append(prgrm.CxIrState.CxIrStateAffordanceLiterals, literal)
}

// CXProgramAffordanceLiteralsTake returns the literals recorded since the
// last call and forgets them.
func (prgrm *CXProgram) CXProgramAffordanceLiteralsTake() []AffordanceLiteral {
	literals := prgrm.CxIrState.CxIrStateAffordanceLiterals
	prgrm.CxIrState.CxIrStateAffordanceLiterals = nil
	return literals
}

// serializeAffordanceMagic starts the bytes serialize gives for a package,
// function or struct, which Deserialize does not load.
const serializeAffordanceMagic = "CXSELECT"

// AffordanceSerialize returns the bytes serialize gives for value: the whole
// program, the bytes in use of a memory segment, the bytes of a variable, or
// a package, function or struct as the serialized program encodes it. A
// variable of a function that has no call on the call stack, and an index
// outside the program, are an error.
// VIOLATION VMALLOC-019: the selection runs the encoder of the serializer, compiler code, #407.
func AffordanceSerialize(prgrm *CXProgram, affordance AffordanceValue) ([]byte, bool) {
	switch affordance.AffordanceValueKind {
	case AffordanceKindProgram:
		b, err := CXProgramSerialize(prgrm, true, nil)
		return b, err == nil
	case AffordanceKindMemory:
		var first, last valuetypes.Pointer
		switch AffordanceMemory(affordance.AffordanceValueTarget) {
		case AffordanceMemoryData:
			first, last = prgrm.Data.StartsAt, prgrm.Data.StartsAt+prgrm.Data.SizeBytes
		case AffordanceMemoryStack:
			first, last = prgrm.Stack.StartsAt, prgrm.Stack.Pointer
		case AffordanceMemoryHeap:
			first, last = prgrm.Heap.StartsAt, prgrm.Heap.StartsAt+prgrm.Heap.Pointer
		default:
			return nil, false
		}
		return affordanceBytes(prgrm, first, last)
	case AffordanceKindGlobal, AffordanceKindLocal:
		return affordanceVariableBytes(prgrm, affordance)
	}
	if int(affordance.AffordanceValuePackage) < 0 || int(affordance.AffordanceValuePackage) >= len(prgrm.CXPackages) {
		return nil, false
	}
	encoder := serializeEncoder{serializeEncoderBytes: make([]byte, 0, 256)}
	encoder.serializeEncoderBytes = append(encoder.serializeEncoderBytes, serializeAffordanceMagic...)
	encoder.serializeEncoderBytes = binary.LittleEndian.AppendUint32(encoder.serializeEncoderBytes, serializeFormatVersion)
	encoder.serializeEncoderBytes = binary.LittleEndian.AppendUint32(encoder.serializeEncoderBytes, uint32(valuetypes.PointerSizeBytes))
	encoder.serializeEncoderBytes = binary.LittleEndian.AppendUint64(encoder.serializeEncoderBytes, uint64(prgrm.Version))
	encoder.serializeEncoderUint(uint64(affordance.AffordanceValueKind))
	pkg := &prgrm.CXPackages[affordance.AffordanceValuePackage]
	switch affordance.AffordanceValueKind {
	case AffordanceKindPackage:
		serializePackage(&encoder, pkg)
		structs := affordanceIndexesSorted(pkg.Structs)
		encoder.serializeEncoderLength(len(structs), false)
		for _, index := range structs {
			serializeStruct(&encoder, &prgrm.CXStructs[index])
		}
		functions := affordanceFunctionsSorted(pkg.Functions)
		encoder.serializeEncoderLength(len(functions), false)
		for _, index := range functions {
			if serializeFunction(prgrm, &encoder, prgrm.CxIrState.CXFunctionMng.CXFunctionGet(index)) != nil {
				return nil, false
			}
		}
	case AffordanceKindFunction:
		if int(affordance.AffordanceValueTarget) < 0 || int(affordance.AffordanceValueTarget) >= prgrm.CXProgramFunctionSlotCount() {
			return nil, false
		}
		fn := prgrm.CXProgramFunctionSlotLive(int(affordance.AffordanceValueTarget))
		if fn == nil || serializeFunction(prgrm, &encoder, fn) != nil {
			return nil, false
		}
	case AffordanceKindStruct:
		if int(affordance.AffordanceValueTarget) < 0 || int(affordance.AffordanceValueTarget) >= len(prgrm.CXStructs) {
			return nil, false
		}
		serializeStruct(&encoder, &prgrm.CXStructs[affordance.AffordanceValueTarget])
	default:
		return nil, false
	}
	return encoder.serializeEncoderBytes, true
}

// affordanceBytes copies the bytes of memory from first up to last.
func affordanceBytes(prgrm *CXProgram, first valuetypes.Pointer, last valuetypes.Pointer) ([]byte, bool) {
	if first > last || int(last) > len(prgrm.Memory) {
		return nil, false
	}
	return append([]byte{}, prgrm.Memory[first:last]...), true
}

// affordanceVariableBytes copies the bytes of a global, or of a variable in
// the innermost call of its function.
func affordanceVariableBytes(prgrm *CXProgram, affordance AffordanceValue) ([]byte, bool) {
	if affordance.AffordanceValueVariable < 0 || uint32(affordance.AffordanceValueVariable) >= prgrm.CxIrState.CXTypeSignatureMng.CXTypeSignatureMngNext {
		return nil, false
	}
	variable := prgrm.CXTypeSignatureFromArrayGet(affordance.AffordanceValueVariable)
	var framePointer valuetypes.Pointer
	if affordance.AffordanceValueKind == AffordanceKindLocal {
		found := false
		for call := int(prgrm.CallStackTop); call >= 0 && call < len(prgrm.CallStack); call-- {
			operator := prgrm.CallStack[call].Function
			if operator != CXFunctionGidNil && CXFunctionGidSlot(operator) == uint32(affordance.AffordanceValueTarget) {
				framePointer = prgrm.CallStack[call].FramePointer
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	address := frameAddress(prgrm, framePointer, variable.OffsetGet(prgrm))
	return affordanceBytes(prgrm, address, address+variable.SizeGet(prgrm, true))
}

// affordanceIndexesSorted returns the indexes of names in increasing order.
func affordanceIndexesSorted[Index ~int](names map[stringpool.StringGid]Index) []Index {
	indexes := make([]Index, 0, len(names))
	for _, index := range names {
		indexes = append(indexes, index)
	}
	slices.Sort(indexes)
	return indexes
}

// CXTypeSignatureWhole reports whether sig names a whole variable, without
// an index, a field or a dereference.
func CXTypeSignatureWhole(prgrm *CXProgram, sig *CXTypeSignature) bool {
	switch sig.Type {
	case TypeAtomic, TypeSliceAtomic:
		return sig.Type == TypeAtomic || len(prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta).Indexes) == 0
	case TypePointerAtomic, TypePointerSliceAtomic:
		return !sig.Deref
	case TypeArrayAtomic, TypePointerArrayAtomic:
		return !sig.Deref && len(prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta).Indexes) == 0
	case TypeStruct, TypePointerStruct:
		return !sig.Deref && len(prgrm.CXTypeSignatureStructFromArrayGet(sig.Meta).Fields) == 0
	case TypeCXArgumentDeprecate:
		arg := prgrm.CXArgFromArrayGet(CXArgumentIndex(sig.Meta))
		return len(arg.Fields) == 0 && len(arg.Indexes) == 0 && len(arg.DereferenceOperations) == 0
	}
	return false
}

// affordanceFunctionsSorted returns the functions of names in slot order.
func affordanceFunctionsSorted(names map[stringpool.StringGid]CXFunctionGid) []CXFunctionGid {
	functions := make([]CXFunctionGid, 0, len(names))
	for _, gid := range names {
		functions = append(functions, gid)
	}
	slices.SortFunc(functions, func(a, b CXFunctionGid) int {
		return cmp.Compare(objmodel.GidIndex(int64(a)), objmodel.GidIndex(int64(b)))
	})
	return functions
}
