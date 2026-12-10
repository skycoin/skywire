package opcodes

import (
	"strconv"

	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file allocates strs, which
	// adds to the GC pressure, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// The built-in str function returns the base 10 string representation of operand 1.
func OpI64ToStr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	formatted := strconv.AppendInt(formatBuffer(prgrm), inputs[0].I64Get(prgrm), 10)
	outputs[0].StrBytesSet(prgrm, formatted)
	formatBufferKeep(prgrm, formatted)
}

// The built-in i8 function returns operand 1 casted from type i64 to type i8.
func OpI64ToI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int8(inputs[0].I64Get(prgrm))
	outputs[0].I8Set(prgrm, outV0)
}

// The built-in i16 function returns operand 1 casted from type i64 to type i16.
func OpI64ToI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int16(inputs[0].I64Get(prgrm))
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in i32 function returns operand 1 casted from type i64 to type i32.
func OpI64ToI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int32(inputs[0].I64Get(prgrm))
	outputs[0].I32Set(prgrm, outV0)
}

// The built-in ui8 function returns operand 1 casted from type i64 to type ui8.
func OpI64ToUI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint8(inputs[0].I64Get(prgrm))
	outputs[0].UI8Set(prgrm, outV0)
}

// The built-in ui16 function returns the operand 1 casted from type i64 to type ui16.
func OpI64ToUI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint16(inputs[0].I64Get(prgrm))
	outputs[0].UI16Set(prgrm, outV0)
}

// The built-in ui32 function returns the operand 1 casted from type i64 to type ui32.
func OpI64ToUI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint32(inputs[0].I64Get(prgrm))
	outputs[0].UI32Set(prgrm, outV0)
}

// The built-in ui64 function returns the operand 1 casted from type i64 to type ui64.
func OpI64ToUI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint64(inputs[0].I64Get(prgrm))
	outputs[0].UI64Set(prgrm, outV0)
}

// The built-in f32 function returns operand 1 casted from type i64 to type f32.
func OpI64ToF32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(inputs[0].I64Get(prgrm))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in f64 function returns operand 1 casted from type i64 to type f64.
func OpI64ToF64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float64(inputs[0].I64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The print built-in function formats its arguments and prints them.
func OpI64Print(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	printFormattedLine(prgrm, strconv.AppendInt(formatBuffer(prgrm), inputs[0].I64Get(prgrm), 10))
}

// The built-in add function returns the sum of the two operands.
func OpI64Add(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) + inputs[1].I64Get(prgrm)
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in sub function returns the difference between the two operands.
func OpI64Sub(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) - inputs[1].I64Get(prgrm)
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in neg function returns the opposit of operand 1.
func OpI64Neg(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := -inputs[0].I64Get(prgrm)
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in mul function returns the product of the two operands.
func OpI64Mul(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) * inputs[1].I64Get(prgrm)
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in div function returns the quotient of the two operands.
func OpI64Div(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	divisor := inputs[1].I64Get(prgrm)
	if divisor == 0 {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeIntegerDivideByZero{})
		return
	}
	outV0 := inputs[0].I64Get(prgrm) / divisor
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in abs function returns the absolute value of the operand.
func OpI64Abs(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	inpV0 := inputs[0].I64Get(prgrm)
	sign := inpV0 >> 63
	outV0 := (inpV0 ^ sign) - sign
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in gt function returns true if operand 1 is greater than operand 2.
func OpI64Gt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) > inputs[1].I64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in gteq function returns true if operand 1 is greater than or
// equal to operand 2.
func OpI64Gteq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) >= inputs[1].I64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in lt function returns true if operand 1 is less than oeprand 2.
func OpI64Lt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) < inputs[1].I64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in lteq function returns true if operand 1 is less than or
// equal to operand 2.
func OpI64Lteq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) <= inputs[1].I64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in eq function returns true if operand 1 is equal to operand 2.
func OpI64Eq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) == inputs[1].I64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in uneq function returns true if operand 1 is different from operand 2.
func OpI64Uneq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) != inputs[1].I64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in mod function returns the remainder of operand 1 divided by operand 2.
func OpI64Mod(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	divisor := inputs[1].I64Get(prgrm)
	if divisor == 0 {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeIntegerDivideByZero{})
		return
	}
	outV0 := inputs[0].I64Get(prgrm) % divisor
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in rand function returns a pseudo random number in [operand 1, operand 2).
func OpI64Rand(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	minimum := inputs[0].I64Get(prgrm)
	maximum := inputs[1].I64Get(prgrm)

	outputs[0].I64Set(prgrm, int64(randomInRange(prgrm, int64(minimum), int64(maximum))))
}

// The built-in bitand function returns the bitwise AND of 2 operands.
func OpI64Bitand(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) & inputs[1].I64Get(prgrm)
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in bitor function returns the bitwise OR of 2 operands.
func OpI64Bitor(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) | inputs[1].I64Get(prgrm)
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in bitxor function returns the bitwise XOR of 2 operands.
func OpI64Bitxor(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) ^ inputs[1].I64Get(prgrm)
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in bitclear function returns the bitwise AND NOT of 2 operands.
func OpI64Bitclear(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I64Get(prgrm) &^ inputs[1].I64Get(prgrm)
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in bitshl function returns bits of operand 1 shifted to the left
// by number of positions specified in operand 2.
func OpI64Bitshl(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int64(inputs[0].I64Get(prgrm) << uint64(inputs[1].I64Get(prgrm)))
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in bitshr function returns bits of operand 1 shifted to the right
// by number of positions specified in operand 2.
func OpI64Bitshr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int64(inputs[0].I64Get(prgrm) >> uint64(inputs[1].I64Get(prgrm)))
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in max function returns the greatest value of the two operands.
func OpI64Max(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	inpV0 := inputs[0].I64Get(prgrm)
	inpV1 := inputs[1].I64Get(prgrm)
	if inpV1 > inpV0 {
		inpV0 = inpV1
	}
	outputs[0].I64Set(prgrm, inpV0)
}

// The built-in min function returns the smallest value of the two operands.
func OpI64Min(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	inpV0 := inputs[0].I64Get(prgrm)
	inpV1 := inputs[1].I64Get(prgrm)
	if inpV1 < inpV0 {
		inpV0 = inpV1
	}
	outputs[0].I64Set(prgrm, inpV0)
}

// OpI64Bitnot returns the bitwise complement of a i64, the unary ^ of Go.
func OpI64Bitnot(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I64Set(prgrm, ^inputs[0].I64Get(prgrm))
}
