package opcodes

import (
	"strconv"

	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file allocates strs, which
	// adds to the GC pressure, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// The built-in str function returns the base 10 string representation of operand 1.
func OpI16ToStr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	formatted := strconv.AppendInt(formatBuffer(prgrm), int64(inputs[0].I16Get(prgrm)), 10)
	outputs[0].StrBytesSet(prgrm, formatted)
	formatBufferKeep(prgrm, formatted)
}

// The built-in i8 function returns operand 1 casted from type i16 to type i8.
func OpI16ToI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int8(inputs[0].I16Get(prgrm))
	outputs[0].I8Set(prgrm, outV0)
}

// The built-in i32 function returns operand 1 casted from type i16 to type i32.
func OpI16ToI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int32(inputs[0].I16Get(prgrm))
	outputs[0].I32Set(prgrm, outV0)
}

// The built-in i64 function returns operand 1 casted from type i16 to type i64.
func OpI16ToI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int64(inputs[0].I16Get(prgrm))
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in ui8 function returns operand 1 casted from type i16 to type ui8.
func OpI16ToUI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint8(inputs[0].I16Get(prgrm))
	outputs[0].UI8Set(prgrm, outV0)
}

// The built-in ui16 function returns the operand 1 casted from type i16 to type ui16.
func OpI16ToUI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint16(inputs[0].I16Get(prgrm))
	outputs[0].UI16Set(prgrm, outV0)
}

// The built-in ui16 function returns the operand 1 casted from type i16 to type ui32.
func OpI16ToUI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint32(inputs[0].I16Get(prgrm))
	outputs[0].UI32Set(prgrm, outV0)
}

// The built-in ui64 function returns the operand 1 casted from type i16 to type ui64.
func OpI16ToUI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint64(inputs[0].I16Get(prgrm))
	outputs[0].UI64Set(prgrm, outV0)
}

// The built-in f32 function returns operand 1 casted from type i16 to type f32.
func OpI16ToF32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(inputs[0].I16Get(prgrm))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in f64 function returns operand 1 casted from type i16 to type f64.
func OpI16ToF64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float64(inputs[0].I16Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The print built-in function formats its arguments and prints them.
func OpI16Print(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	printFormattedLine(prgrm, strconv.AppendInt(formatBuffer(prgrm), int64(inputs[0].I16Get(prgrm)), 10))
}

// The built-in add function returns the sum of two i16 numbers.
func OpI16Add(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) + inputs[1].I16Get(prgrm)
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in sub function returns the difference of two i16 numbers.
func OpI16Sub(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) - inputs[1].I16Get(prgrm)
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in neg function returns the opposite of operand 1.
func OpI16Neg(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := -inputs[0].I16Get(prgrm)
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in mul function returns the product of two i16 numbers.
func OpI16Mul(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) * inputs[1].I16Get(prgrm)
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in div function returns the quotient of two i16 numbers.
func OpI16Div(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	divisor := inputs[1].I16Get(prgrm)
	if divisor == 0 {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeIntegerDivideByZero{})
		return
	}
	outV0 := inputs[0].I16Get(prgrm) / divisor
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in abs function returns the absolute number of the number.
func OpI16Abs(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	V0 := inputs[0].I16Get(prgrm)
	sign := V0 >> 15
	outV0 := (V0 ^ sign) - sign
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in gt function returns true if operand 1 is greater than operand 2.
func OpI16Gt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) > inputs[1].I16Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in gteq function returns true if operand 1 is greater than or
// equal to operand 2.
func OpI16Gteq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) >= inputs[1].I16Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in lt function returns true if operand 1 is less than operand 2.
func OpI16Lt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) < inputs[1].I16Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in lteq function returns true if operand 1 is less than or equal
// to operand 1.
func OpI16Lteq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) <= inputs[1].I16Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in eq function returns true if operand 1 is equal to operand 2.
func OpI16Eq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) == inputs[1].I16Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in uneq function returns true if operand 1 is different from operand 2.
func OpI16Uneq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) != inputs[1].I16Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in mod function returns the remainder of operand 1 / operand 2.
func OpI16Mod(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	divisor := inputs[1].I16Get(prgrm)
	if divisor == 0 {
		ast.RuntimeFaultRaise(prgrm, ast.RuntimeIntegerDivideByZero{})
		return
	}
	outV0 := inputs[0].I16Get(prgrm) % divisor
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in rand function returns a pseudo random number in [operand 1, operand 2).
func OpI16Rand(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	minimum := inputs[0].I16Get(prgrm)
	maximum := inputs[1].I16Get(prgrm)

	outputs[0].I16Set(prgrm, int16(randomInRange(prgrm, int64(minimum), int64(maximum))))
}

// The built-in bitand function returns the bitwise AND of 2 operands.
func OpI16Bitand(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) & inputs[1].I16Get(prgrm)
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in bitor function returns the bitwise OR of 2 operands.
func OpI16Bitor(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) | inputs[1].I16Get(prgrm)
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in bitxor function returns the bitwise XOR of 2 operands.
func OpI16Bitxor(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) ^ inputs[1].I16Get(prgrm)
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in bitclear function returns the bitwise AND NOT of 2 operands.
func OpI16Bitclear(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].I16Get(prgrm) &^ inputs[1].I16Get(prgrm)
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in bitshl function returns bits of operand 1 shifted to the left
// by number of positions specified in operand 2.
func OpI16Bitshl(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int16(inputs[0].I16Get(prgrm) << uint16(inputs[1].I16Get(prgrm)))
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in bitshr function returns bits of operand 1 shifted to the right
// by number of positions specified in operand 2.
func OpI16Bitshr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int16(inputs[0].I16Get(prgrm) >> uint16(inputs[1].I16Get(prgrm)))
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in max function returns the biggest of the two operands.
func OpI16Max(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	inpV0 := inputs[0].I16Get(prgrm)
	inpV1 := inputs[1].I16Get(prgrm)
	if inpV1 > inpV0 {
		inpV0 = inpV1
	}
	outputs[0].I16Set(prgrm, inpV0)
}

// The built-in min function returns the smallest of the two operands.
func OpI16Min(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	inpV0 := inputs[0].I16Get(prgrm)
	inpV1 := inputs[1].I16Get(prgrm)
	if inpV1 < inpV0 {
		inpV0 = inpV1
	}
	outputs[0].I16Set(prgrm, inpV0)
}

// OpI16Bitnot returns the bitwise complement of a i16, the unary ^ of Go.
func OpI16Bitnot(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I16Set(prgrm, ^inputs[0].I16Get(prgrm))
}
