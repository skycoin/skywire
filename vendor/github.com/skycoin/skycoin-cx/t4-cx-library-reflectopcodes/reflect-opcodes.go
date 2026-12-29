// Package reflectopcodes holds the old loop form of the reflect library,
// the opcodes of opcodetable.OpcodeGroupReflect (decision D150). The vm and
// the native runtime read the same table from the data segment.
package reflectopcodes

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	reflecttable "github.com/skycoin/skycoin-cx/t2-cx-core-reflecttable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// LibraryPrepare builds the type table of prgrm when it calls the reflect,
// the serialize or the meta library, before the old loop runs it, so no opcode builds anything.
func LibraryPrepare(prgrm *ast.CXProgram) {
	prgrm.CxRunState.CxRunStateLibraries[opcodetable.LibraryCodeReflect] = nil
	if ast.ReflectTableUsed(prgrm) {
		prgrm.ProgramReflectTableSet(ast.ReflectTableBuild(prgrm))
	}
}

// cxValueBytes returns the bytes of value in place in program memory, so a
// write reaches the variable.
func cxValueBytes(prgrm *ast.CXProgram, cxValue *ast.CXValue) []byte {
	end := uint64(cxValue.Offset) + uint64(cxValue.SizeBytes)
	if end > uint64(len(prgrm.Memory)) {
		return nil
	}
	return prgrm.Memory[cxValue.Offset:end]
}

func table(prgrm *ast.CXProgram) []byte {
	return prgrm.ProgramReflectTableOf().ReflectTableBytes
}

// OpCxTypeOfValueGet writes the type the compiler found for the value.
func OpCxTypeOfValueGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	index, found := prgrm.ProgramReflectTableOf().ReflectTableTypes[inputs[0].TypeSignature.Index]
	if !found {
		outputs[0].I64Set(prgrm, 0)
		return
	}
	outputs[0].I64Set(prgrm, reflecttable.TypeOfIndex(table(prgrm), index))
}

func OpCxStructFieldValueRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.StructFieldValueRead(table(prgrm), cxValueBytes(prgrm, &inputs[0]), inputs[1].I64Get(prgrm), inputs[2].I32Get(prgrm), cxValueBytes(prgrm, &inputs[3])))
}

func OpCxStructFieldValueWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.StructFieldValueWrite(table(prgrm), cxValueBytes(prgrm, &inputs[0]), inputs[1].I64Get(prgrm), inputs[2].I32Get(prgrm), cxValueBytes(prgrm, &inputs[3])))
}

func OpCxStringPoolTextRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.NameTextRead(table(prgrm), inputs[0].I64Get(prgrm), cxValueBytes(prgrm, &inputs[1])))
}

func OpCxTypeKindGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.TypeKindGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxTypeNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.TypeNameGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxTypeSizeInBytesGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.TypeSizeInBytesGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxTypeAlignmentInBytesGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.TypeAlignmentInBytesGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxStructFieldCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.StructFieldCountGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxStructMethodCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.StructMethodCountGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxArrayLengthGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.ArrayLengthGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxArrayElementTypeGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.ArrayElementTypeGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxSliceElementTypeGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.SliceElementTypeGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxPointerElementTypeGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.PointerElementTypeGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxFunctionNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.FunctionNameGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxFunctionInputCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.FunctionInputCountGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxFunctionOutputCountGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.FunctionOutputCountGet(table(prgrm), inputs[0].I64Get(prgrm)))
}

func OpCxStructFieldNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.StructFieldNameGet(table(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxStructFieldTypeGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.StructFieldTypeGet(table(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxStructFieldOffsetInBytesGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.StructFieldOffsetInBytesGet(table(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxStructMethodNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.StructMethodNameGet(table(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxStructMethodFunctionGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.StructMethodFunctionGet(table(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxFunctionInputTypeGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.FunctionInputTypeGet(table(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxFunctionOutputTypeGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, reflecttable.FunctionOutputTypeGet(table(prgrm), inputs[0].I64Get(prgrm), inputs[1].I32Get(prgrm)))
}

func OpCxStructFieldOrdinalByNameGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.StructFieldOrdinalByNameGet(table(prgrm), inputs[0].I64Get(prgrm), inputs[1].I64Get(prgrm)))
}
