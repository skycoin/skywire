// Package serializeopcodes holds the old loop form of the serialize
// library, the opcodes of opcodetable.OpcodeGroupSerialize (decision D150).
// It encodes from the type table of the reflect library, which the vm and
// the native runtime read from the data segment.
package serializeopcodes

import (
	reflecttable "github.com/skycoin/skycoin-cx/t2-cx-core-reflecttable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// cxValueBytes returns the bytes of value in place in program memory, so a
// decode reaches the variable.
func cxValueBytes(prgrm *ast.CXProgram, cxValue *ast.CXValue) []byte {
	end := uint64(cxValue.Offset) + uint64(cxValue.SizeBytes)
	if end > uint64(len(prgrm.Memory)) {
		return nil
	}
	return prgrm.Memory[cxValue.Offset:end]
}

func OpCxSerializeEncodedSizeInBytesGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.TypeEncodedSizeInBytesGet(prgrm.ProgramReflectTableOf().ReflectTableBytes, inputs[0].I64Get(prgrm)))
}

func OpCxSerializeValueEncode(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.ValueEncode(prgrm.ProgramReflectTableOf().ReflectTableBytes, prgrm.Memory, cxValueBytes(prgrm, &inputs[0]), inputs[1].I64Get(prgrm), cxValueBytes(prgrm, &inputs[2])))
}

func OpCxSerializeValueDecode(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, reflecttable.ValueDecode(prgrm.ProgramReflectTableOf().ReflectTableBytes, prgrm.Memory, cxValueBytes(prgrm, &inputs[0]), cxValueBytes(prgrm, &inputs[1]), inputs[2].I64Get(prgrm)))
}
