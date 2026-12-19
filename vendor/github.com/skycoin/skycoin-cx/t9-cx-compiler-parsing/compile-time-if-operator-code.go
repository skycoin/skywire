package parsing

// compileTimeIfOperatorCode is a binary operator of a condition, named as in
// the Go specification (https://go.dev/ref/spec#Operators).
type compileTimeIfOperatorCode int32

const (
	compileTimeIfOperatorCodeConditionalOr compileTimeIfOperatorCode = iota
	compileTimeIfOperatorCodeConditionalAnd
	compileTimeIfOperatorCodeEqual
	compileTimeIfOperatorCodeNotEqual
	compileTimeIfOperatorCodeLess
	compileTimeIfOperatorCodeLessOrEqual
	compileTimeIfOperatorCodeGreater
	compileTimeIfOperatorCodeGreaterOrEqual
	compileTimeIfOperatorCodeSum
	compileTimeIfOperatorCodeDifference
	compileTimeIfOperatorCodeBitwiseOr
	compileTimeIfOperatorCodeBitwiseXor
	compileTimeIfOperatorCodeProduct
	compileTimeIfOperatorCodeQuotient
	compileTimeIfOperatorCodeRemainder
	compileTimeIfOperatorCodeLeftShift
	compileTimeIfOperatorCodeRightShift
	compileTimeIfOperatorCodeBitwiseAnd
	compileTimeIfOperatorCodeBitClear
	compileTimeIfOperatorCodeCount
)

// compileTimeIfOperatorCodeFind returns the binary operator written
// operatorText.
func compileTimeIfOperatorCodeFind(operatorText string) (compileTimeIfOperatorCode, bool) {
	for code, text := range compileTimeIfOperatorTexts {
		if text == operatorText {
			return compileTimeIfOperatorCode(code), true
		}
	}
	return 0, false
}
