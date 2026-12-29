// VIOLATION HOST-111: M, sin, pow and others of Go differ by processor in the last bit, needs one own implementation.

package opcodes

import (
	"math"
	"strconv"

	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file allocates strs, which
	// adds to the GC pressure, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// The built-in str function returns the base 10 string representation of operand 1.
func OpF64ToStr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	formatted := strconv.AppendFloat(formatBuffer(prgrm), inputs[0].F64Get(prgrm), 'f', -1, 64)
	outputs[0].StrBytesSet(prgrm, formatted)
	formatBufferKeep(prgrm, formatted)
}

// The built-in i8 function returns operand 1 casted from type f64 to type i8.
func OpF64ToI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int8(inputs[0].F64Get(prgrm))
	outputs[0].I8Set(prgrm, outV0)
}

// The built-in i16 function returns operand 1 casted from type f64 to type i16.
func OpF64ToI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int16(inputs[0].F64Get(prgrm))
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in i32 function return operand 1 casted from type f64 to type i32.
func OpF64ToI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int32(inputs[0].F64Get(prgrm))
	outputs[0].I32Set(prgrm, outV0)
}

// The built-in i64 function returns operand 1 casted from type f64 to type i64.
func OpF64ToI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int64(inputs[0].F64Get(prgrm))
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in ui8 function returns operand 1 casted from type f64 to type ui8.
func OpF64ToUI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint8(inputs[0].F64Get(prgrm))
	outputs[0].UI8Set(prgrm, outV0)
}

// The built-in ui16 function returns the operand 1 casted from type f64 to type ui16.
func OpF64ToUI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint16(inputs[0].F64Get(prgrm))
	outputs[0].UI16Set(prgrm, outV0)
}

// The built-in ui32 function returns the operand 1 casted from type f64 to type ui32.
func OpF64ToUI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint32(inputs[0].F64Get(prgrm))
	outputs[0].UI32Set(prgrm, outV0)
}

// The built-in ui64 function returns the operand 1 casted from type f64 to type ui64.
func OpF64ToUI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint64(inputs[0].F64Get(prgrm))
	outputs[0].UI64Set(prgrm, outV0)
}

// The built-in f32 function returns operand 1 casted from type f64 to type f32.
func OpF64ToF32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(inputs[0].F64Get(prgrm))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in isnan function returns true if operand is nan value.
func OpF64Isnan(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.IsNaN(inputs[0].F64Get(prgrm))
	outputs[0].BoolSet(prgrm, outV0)
}

// The print built-in function formats its arguments and prints them.
func OpF64Print(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	printFormattedLine(prgrm, strconv.AppendFloat(formatBuffer(prgrm), inputs[0].F64Get(prgrm), 'g', -1, 64))
}

// The built-in add function returns the sum of the two operands.
func OpF64Add(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) + inputs[1].F64Get(prgrm)
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in sub function returns the difference between the two operands.
func OpF64Sub(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) - inputs[1].F64Get(prgrm)
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in neg function returns the opposite of operand 1.
func OpF64Neg(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := -inputs[0].F64Get(prgrm)
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in mul function returns the product of the two operands.
func OpF64Mul(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) * inputs[1].F64Get(prgrm)
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in div function returns the quotient between the two operands.
func OpF64Div(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) / inputs[1].F64Get(prgrm)
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in mod function return the floating-point remainder of operand 1 divided by operand 2.
func OpF64Mod(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Mod(inputs[0].F64Get(prgrm), inputs[1].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in abs function returns the absolute value of the operand.
func OpF64Abs(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Abs(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in pow function returns x**n for n>0 otherwise 1.
func OpF64Pow(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Pow(inputs[0].F64Get(prgrm), inputs[1].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in gt function returns true if operand 1 is larger than operand 2.
func OpF64Gt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) > inputs[1].F64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in gteq function returns true if operand 1 is greater than or
// equal to operand 2.
func OpF64Gteq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) >= inputs[1].F64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in lt function returns true if operand 1 is less than operand 2.
func OpF64Lt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) < inputs[1].F64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in lteq function returns true if operand 1 is less than or equal
// to operand 2.
func OpF64Lteq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) <= inputs[1].F64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in eq function returns true if operand 1 is equal to operand 2.
func OpF64Eq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) == inputs[1].F64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in uneq function returns true if operand 1 is different from operand 2.
func OpF64Uneq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F64Get(prgrm) != inputs[1].F64Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in rand function returns a pseudo-random number in [0.0,1.0) from the seeded source of a chain or the default Source.
func OpF64Rand(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F64Set(prgrm, float64(randomUint64(prgrm)>>11)/(1<<53))
}

// The built-in acos function returns the arc cosine of the operand.
func OpF64Acos(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Acos(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in cos function returns the cosine of the operand.
func OpF64Cos(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Cos(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in asin function returns the arc sine of the operand.
func OpF64Asin(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Asin(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in sin function returns the sine of the operand.
func OpF64Sin(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Sin(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in sqrt function returns the square root of the operand.
func OpF64Sqrt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Sqrt(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in log function returns the natural logarithm of the operand.
func OpF64Log(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Log(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in log2 function returns the 2-logarithm of the operand.
func OpF64Log2(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Log2(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in log10 function returns the 10-logarithm of the operand.
func OpF64Log10(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Log10(inputs[0].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in max function returns the largest value of the two operands.
func OpF64Max(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Max(inputs[0].F64Get(prgrm), inputs[1].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in min function returns the smallest value of the two operands.
func OpF64Min(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.Min(inputs[0].F64Get(prgrm), inputs[1].F64Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// OpF64Bits returns the IEEE 754 bits of a f64, math.Float64bits of Go.
func OpF64Bits(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].UI64Set(prgrm, math.Float64bits(inputs[0].F64Get(prgrm)))
}

// OpF64OfBits returns the f64 of IEEE 754 bits, math.Float64frombits of Go.
func OpF64OfBits(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F64Set(prgrm, math.Float64frombits(inputs[0].UI64Get(prgrm)))
}

// OpF64Exp returns e raised to the operand, math.Exp of Go.
func OpF64Exp(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F64Set(prgrm, math.Exp(inputs[0].F64Get(prgrm)))
}

// OpF64Tan returns the tangent of the operand, math.Tan of Go.
func OpF64Tan(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F64Set(prgrm, math.Tan(inputs[0].F64Get(prgrm)))
}

// OpF64Atan returns the arc tangent of the operand, math.Atan of Go.
func OpF64Atan(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F64Set(prgrm, math.Atan(inputs[0].F64Get(prgrm)))
}

// OpF64Tanh returns the hyperbolic tangent of the operand, math.Tanh of Go.
func OpF64Tanh(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F64Set(prgrm, math.Tanh(inputs[0].F64Get(prgrm)))
}

// OpF64Floor returns the largest integer value not greater than the operand, math.Floor of Go.
func OpF64Floor(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F64Set(prgrm, math.Floor(inputs[0].F64Get(prgrm)))
}

// OpF64Atan2 returns the arc tangent of y/x in the quadrant of the signs, math.Atan2(y, x) of Go.
func OpF64Atan2(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F64Set(prgrm, math.Atan2(inputs[0].F64Get(prgrm), inputs[1].F64Get(prgrm)))
}
