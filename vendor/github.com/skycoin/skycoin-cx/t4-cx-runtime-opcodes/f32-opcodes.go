// VIOLATION HOST-110: M, sin, pow and others of Go differ by processor in the last bit, needs one own implementation.

package opcodes

import (
	"math"
	"strconv"

	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. This file allocates strs, which
	// adds to the GC pressure, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// The built-in str function returns the base 10 string representation of operand 1.
func OpF32ToStr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	formatted := strconv.AppendFloat(formatBuffer(prgrm), float64(inputs[0].F32Get(prgrm)), 'f', -1, 32)
	outputs[0].StrBytesSet(prgrm, formatted)
	formatBufferKeep(prgrm, formatted)
}

// The built-in i8 function returns operand 1 casted from type f32 to type i8.
func OpF32ToI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int8(inputs[0].F32Get(prgrm))
	outputs[0].I8Set(prgrm, outV0)
}

// The built-in i16 function returns operand 1 casted from type f32 to type i16.
func OpF32ToI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int16(inputs[0].F32Get(prgrm))
	outputs[0].I16Set(prgrm, outV0)
}

// The built-in i32 function return operand 1 casted from type f32 to type i32.
func OpF32ToI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int32(inputs[0].F32Get(prgrm))
	outputs[0].I32Set(prgrm, outV0)
}

// The built-in i64 function returns operand 1 casted from type f32 to type i64.
func OpF32ToI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := int64(inputs[0].F32Get(prgrm))
	outputs[0].I64Set(prgrm, outV0)
}

// The built-in ui8 function returns operand 1 casted from type f32 to type ui8.
func OpF32ToUI8(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint8(inputs[0].F32Get(prgrm))
	outputs[0].UI8Set(prgrm, outV0)
}

// The built-in ui16 function returns the operand 1 casted from type f32 to type ui16.
func OpF32ToUI16(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint16(inputs[0].F32Get(prgrm))
	outputs[0].UI16Set(prgrm, outV0)
}

// The built-in ui32 function returns the operand 1 casted from type f32 to type ui32.
func OpF32ToUI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint32(inputs[0].F32Get(prgrm))
	outputs[0].UI32Set(prgrm, outV0)
}

// The built-in ui64 function returns the operand 1 casted from type f32 to type ui64.
func OpF32ToUI64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := uint64(inputs[0].F32Get(prgrm))
	outputs[0].UI64Set(prgrm, outV0)
}

// The built-in f64 function returns operand 1 casted from type f32 to type f64.
func OpF32ToF64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float64(inputs[0].F32Get(prgrm))
	outputs[0].F64Set(prgrm, outV0)
}

// The built-in isnan function returns true if operand is nan value.
func OpF32Isnan(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := math.IsNaN(float64(inputs[0].F32Get(prgrm)))
	outputs[0].BoolSet(prgrm, outV0)
}

// The print built-in function formats its arguments and prints them.
func OpF32Print(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	printFormattedLine(prgrm, strconv.AppendFloat(formatBuffer(prgrm), float64(inputs[0].F32Get(prgrm)), 'g', -1, 32))
}

// The built-in add function returns the sum of the two operands.
func OpF32Add(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) + inputs[1].F32Get(prgrm)
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in sub function returns the difference between the two operands.
func OpF32Sub(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) - inputs[1].F32Get(prgrm)
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in neg function returns the opposite of operand 1.
func OpF32Neg(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := -inputs[0].F32Get(prgrm)
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in mul function returns the product of the two operands.
func OpF32Mul(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) * inputs[1].F32Get(prgrm)
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in div function returns the quotient between the two operands.
func OpF32Div(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) / inputs[1].F32Get(prgrm)
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in mod function return the floating-point remainder of operand 1 divided by operand 2.
func OpF32Mod(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Mod(float64(inputs[0].F32Get(prgrm)), float64(inputs[1].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in abs function returns the absolute value of the operand.
func OpF32Abs(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Abs(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in pow function returns x**n for n>0 otherwise 1.
func OpF32Pow(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Pow(float64(inputs[0].F32Get(prgrm)), float64(inputs[1].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in gt function returns true if operand 1 is greater than operand 2.
func OpF32Gt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) > inputs[1].F32Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in gteq function returns true if the operand 1 is greater than or
// equal to operand 2.
func OpF32Gteq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) >= inputs[1].F32Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in lt function returns true if operand 1 is less than operand 2.
func OpF32Lt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) < inputs[1].F32Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in lteq function returns true if operand 1 is less than or
// equal to operand 2.
func OpF32Lteq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) <= inputs[1].F32Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in eq function returns true if operand 1 is equal to operand 2.
func OpF32Eq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) == inputs[1].F32Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in uneq function returns true operand1 is different from operand 2.
func OpF32Uneq(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := inputs[0].F32Get(prgrm) != inputs[1].F32Get(prgrm)
	outputs[0].BoolSet(prgrm, outV0)
}

// The built-in rand function returns a pseudo-random number in [0.0,1.0) from the seeded source of a chain or the default Source
func OpF32Rand(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F32Set(prgrm, float32(randomUint64(prgrm)>>40)/(1<<24))
}

// The built-in acos function returns the arc cosine of the operand.
func OpF32Acos(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Acos(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in cos function returns the cosine of the operand.
func OpF32Cos(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Cos(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in asin function returns the arc sine of the operand.
func OpF32Asin(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Asin(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in sin function returns the sine of the operand.
func OpF32Sin(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Sin(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in sqrt function returns the square root of the operand.
func OpF32Sqrt(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Sqrt(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in log function returns the natural logarithm of the operand.
func OpF32Log(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Log(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in log2 function returns the 2-logarithm of the operand.
func OpF32Log2(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Log2(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in log10 function returns the 10-logarithm of the operand.
func OpF32Log10(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Log10(float64(inputs[0].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in max function returns the largest value of the two operands.
func OpF32Max(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Max(float64(inputs[0].F32Get(prgrm)), float64(inputs[1].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// The built-in min function returns the smallest value of the two operands.
func OpF32Min(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := float32(math.Min(float64(inputs[0].F32Get(prgrm)), float64(inputs[1].F32Get(prgrm))))
	outputs[0].F32Set(prgrm, outV0)
}

// OpF32Bits returns the IEEE 754 bits of a f32, math.Float32bits of Go.
func OpF32Bits(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].UI32Set(prgrm, math.Float32bits(inputs[0].F32Get(prgrm)))
}

// OpF32OfBits returns the f32 of IEEE 754 bits, math.Float32frombits of Go.
func OpF32OfBits(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F32Set(prgrm, math.Float32frombits(inputs[0].UI32Get(prgrm)))
}

// OpF32Exp returns e raised to the operand, math.Exp of Go.
func OpF32Exp(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F32Set(prgrm, float32(math.Exp(float64(inputs[0].F32Get(prgrm)))))
}

// OpF32Tan returns the tangent of the operand, math.Tan of Go.
func OpF32Tan(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F32Set(prgrm, float32(math.Tan(float64(inputs[0].F32Get(prgrm)))))
}

// OpF32Atan returns the arc tangent of the operand, math.Atan of Go.
func OpF32Atan(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F32Set(prgrm, float32(math.Atan(float64(inputs[0].F32Get(prgrm)))))
}

// OpF32Tanh returns the hyperbolic tangent of the operand, math.Tanh of Go.
func OpF32Tanh(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F32Set(prgrm, float32(math.Tanh(float64(inputs[0].F32Get(prgrm)))))
}

// OpF32Floor returns the largest integer value not greater than the operand, math.Floor of Go.
func OpF32Floor(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F32Set(prgrm, float32(math.Floor(float64(inputs[0].F32Get(prgrm)))))
}

// OpF32Atan2 returns the arc tangent of y/x in the quadrant of the signs, math.Atan2(y, x) of Go.
func OpF32Atan2(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].F32Set(prgrm, float32(math.Atan2(float64(inputs[0].F32Get(prgrm)), float64(inputs[1].F32Get(prgrm)))))
}
