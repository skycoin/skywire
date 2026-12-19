package ast

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// ReflectTable is the type table of the reflect library for one program
// (decision D150). ReflectTableTypes gives the type number of the value
// each reflect.CxTypeOfValueGet call passes, by the signature of its input.
type ReflectTable struct {
	ReflectTableBytes []byte
	ReflectTableTypes map[CXTypeSignatureIndex]int32
}

// ReflectTableUsed reports whether prgrm calls a library that reads or writes
// the type table, reflect, serialize, meta or compiler.
func ReflectTableUsed(prgrm *CXProgram) bool {
	used := &prgrm.ProgramLibrariesUsed
	return used[opcodetable.LibraryCodeReflect] || used[opcodetable.LibraryCodeSerialize] || used[opcodetable.LibraryCodeMeta] || used[opcodetable.LibraryCodeCompiler]
}

// ReflectTableBuild builds the type table of prgrm from the values its
// reflect.CxTypeOfValueGet calls pass and every type they reach, in function
// and expression order, so every form builds the same bytes. It runs before
// the run, never in the run loop.
// A program that calls the meta library gets room for the records meta adds,
// and one that calls the compiler library for the types of a parsed program.
func ReflectTableBuild(prgrm *CXProgram) ReflectTable {
	rb := &reflectTableBuilder{
		program:    prgrm,
		scalars:    map[valuetypes.Code]int32{},
		structs:    map[*CXStruct]int32{},
		composites: map[reflectTableComposite]int32{},
		functions:  map[*CXFunction]int32{},
	}
	rb.builder.BuilderMetaRoom = prgrm.ProgramLibrariesUsed[opcodetable.LibraryCodeMeta] || prgrm.ProgramLibrariesUsed[opcodetable.LibraryCodeCompiler]
	table := ReflectTable{ReflectTableTypes: map[CXTypeSignatureIndex]int32{}}
	for index := 0; index < prgrm.CXProgramFunctionSlotCount(); index++ {
		fn := prgrm.CXProgramFunctionSlotLive(index)
		if fn == nil || fn.BuiltIn() {
			continue
		}
		for line := range fn.Expressions {
			expr := &fn.Expressions[line]
			if expr.Type != CXOperationTypeAtomicOperator {
				continue
			}
			cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
			if err != nil {
				continue
			}
			operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(cxAtomicOp.Callee)
			if operator == nil || operator.Opcode != opcodetable.OpcodeReflectCxTypeOfValueGet {
				continue
			}
			inputs := cxAtomicOp.InputsGet(prgrm)
			if len(inputs) != 1 {
				continue
			}
			table.ReflectTableTypes[inputs[0]] = rb.valueType(prgrm.CXTypeSignatureFromArrayGet(inputs[0]))
		}
	}
	table.ReflectTableBytes = rb.builder.BuilderEncode()
	return table
}

// ReflectTableDeclarationsBuild builds a type table of structs and
// functions of prgrm and every type they reach, for the compiler library,
// which appends it to the table of the running program (decision D152).
// structTypes and functionRecords give the record number of each.
func ReflectTableDeclarationsBuild(prgrm *CXProgram, structs []*CXStruct, functions []*CXFunction) (table []byte, structTypes []int32, functionRecords []int32) {
	rb := &reflectTableBuilder{
		program:    prgrm,
		scalars:    map[valuetypes.Code]int32{},
		structs:    map[*CXStruct]int32{},
		composites: map[reflectTableComposite]int32{},
		functions:  map[*CXFunction]int32{},
	}
	structTypes = make([]int32, len(structs))
	for i, strct := range structs {
		structTypes[i] = rb.structType(strct)
	}
	functionRecords = make([]int32, len(functions))
	for i, fn := range functions {
		functionRecords[i] = rb.functionRecord(fn)
	}
	return rb.builder.BuilderEncode(), structTypes, functionRecords
}
