package parsing

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// compileTimeIfKindNames names each kind in errors.
var compileTimeIfKindNames = [...]string{"bool", "integer", "str"}

// compileTimeIfBuiltinTexts is the name a program writes after cx. for each
// built-in.
var compileTimeIfBuiltinTexts = [compileTimeIfBuiltinCodeCount]string{"OS", "ARCH", "Executor", "HostIndependent", "Version", "LibraryEnabled"}

// compileTimeIfBuiltinHostFacts are the built-ins whose value depends on the
// host or the build, which a host independent program may not read.
var compileTimeIfBuiltinHostFacts = [compileTimeIfBuiltinCodeCount]bool{
	compileTimeIfBuiltinCodeOperatingSystem: true,
	compileTimeIfBuiltinCodeArchitecture:    true,
	compileTimeIfBuiltinCodeExecutor:        true,
}

// compileTimeIfOperatorTexts is how a program writes each binary operator.
var compileTimeIfOperatorTexts = [compileTimeIfOperatorCodeCount]string{"||", "&&", "==", "!=", "<", "<=", ">", ">=", "+", "-", "|", "^", "*", "/", "%", "<<", ">>", "&", "&^"}

// compileTimeIfOperatorPrecedences is the binding of each binary operator, as
// in Go (https://go.dev/ref/spec#Operator_precedence).
var compileTimeIfOperatorPrecedences = [compileTimeIfOperatorCodeCount]int{1, 2, 3, 3, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 5, 5, 5}

// compileTimeIfExpand returns sources with every compile-time #if resolved.
// The directives and the branches not taken become spaces and the newlines
// stay, so the taken code is where it was and compiles as if written plainly.
// It records an error for each bad directive and returns false after one.
func compileTimeIfExpand(prgrm *ast.CXProgram, sources []string, fileNames []ast.CXSourceFilePathText) ([]string, bool) {
	var constants map[compileTimeIfConstKey]*compileTimeIfConst
	expanded := make([]string, len(sources))
	succeeded := true
	for i, source := range sources {
		if !strings.Contains(source, "#") {
			expanded[i] = source
			continue
		}
		if constants == nil {
			constants = compileTimeIfConstantsRead(sources)
		}
		pass := compileTimeIfPass{program: prgrm, source: source, tokens: constTokensRead(source), output: []byte(source), constants: constants}
		if i < len(fileNames) {
			pass.file = prgrm.CXProgramSourceFileIntern(fileNames[i])
		} else {
			pass.file = ast.SourceFileGidNil
		}
		pass.packageName = compileTimeIfPackageName(pass.tokens)
		pass.regionScan(0, len(pass.tokens), true)
		expanded[i] = string(pass.output)
		succeeded = succeeded && !pass.failed
	}
	return expanded, succeeded
}

// compileTimeIfPackageName returns the name of the package clause of tokens.
func compileTimeIfPackageName(tokens []constToken) ast.CXNameText {
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].constTokenText == "package" {
			return ast.CXNameText(tokens[i+1].constTokenText)
		}
	}
	return ""
}

// compileTimeIfConstantsRead returns the package-level consts of sources
// outside any #if, keyed by package and name.
func compileTimeIfConstantsRead(sources []string) map[compileTimeIfConstKey]*compileTimeIfConst {
	constants := map[compileTimeIfConstKey]*compileTimeIfConst{}
	for _, source := range sources {
		tokens := constTokensRead(constDeclarationsExpand(source))
		packageName := compileTimeIfPackageName(tokens)
		depth := 0
		for i := 0; i < len(tokens); i++ {
			switch tokens[i].constTokenText {
			case "{", "(", "[":
				depth++
				continue
			case "}", ")", "]":
				depth--
				continue
			}
			if depth != 0 || tokens[i].constTokenText != "const" {
				continue
			}
			end, specs := constDeclarationSpecs(tokens, i+1)
			for _, spec := range specs {
				compileTimeIfConstSpecRead(constants, packageName, tokens[spec[0]:spec[1]])
			}
			i = end - 1
		}
	}
	return constants
}

// compileTimeIfHostIndependentRefusal is the error of a host fact in a host
// independent program.
func compileTimeIfHostIndependentRefusal(builtin compileTimeIfBuiltinCode) string {
	return "a host independent program cannot read cx." + compileTimeIfBuiltinTexts[builtin] + " in #if, which depends on the host"
}

// compileTimeIfLiteralInteger reads an integer literal with or without a
// type suffix. A float literal is refused.
func compileTimeIfLiteralInteger(text string) (compileTimeIfValue, string) {
	literalValue := compileTimeIfValue{valueKind: compileTimeIfKindInteger}
	digits := text
	hex := strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X")
	if !hex && (strings.ContainsAny(text, ".eE") || strings.HasSuffix(text, "D")) {
		return literalValue, "a float " + text + " in #if, which takes integers, bools and strs"
	}
	for _, suffix := range []string{"UL", "UB", "UH", "U", "L", "B", "H"} {
		if !strings.HasSuffix(digits, suffix) {
			continue
		}
		if _, err := strconv.ParseUint(digits, 0, 64); hex && err == nil {
			break
		}
		digits = strings.TrimSuffix(digits, suffix)
		break
	}
	parsedUint, err := strconv.ParseUint(digits, 0, 64)
	if err != nil {
		return literalValue, "bad integer " + text
	}
	// A literal above the int64 range wraps to a negative value, as int64 of
	// it did. The second bound always holds and keeps each conversion checked.
	if parsedUint <= math.MaxInt64 {
		literalValue.valueInteger = int64(parsedUint)
	} else if wrapped := parsedUint - 1<<63; wrapped <= math.MaxInt64 {
		literalValue.valueInteger = math.MinInt64 + int64(wrapped)
	}
	return literalValue, ""
}

// compileTimeIfBinary applies the binary operator to left and right.
func compileTimeIfBinary(operator compileTimeIfOperatorCode, left compileTimeIfValue, right compileTimeIfValue) (compileTimeIfValue, string) {
	if left.valueKind != right.valueKind {
		return left, fmt.Sprintf("%s %s %s", compileTimeIfKindNames[left.valueKind], compileTimeIfOperatorTexts[operator], compileTimeIfKindNames[right.valueKind])
	}
	truth := func(operationTruth bool) (compileTimeIfValue, string) {
		return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: operationTruth}, ""
	}
	integer := func(operationInteger int64) (compileTimeIfValue, string) {
		return compileTimeIfValue{valueKind: compileTimeIfKindInteger, valueInteger: operationInteger}, ""
	}
	switch left.valueKind {
	case compileTimeIfKindBool:
		switch operator {
		case compileTimeIfOperatorCodeConditionalAnd:
			return truth(left.valueTruth && right.valueTruth)
		case compileTimeIfOperatorCodeConditionalOr:
			return truth(left.valueTruth || right.valueTruth)
		case compileTimeIfOperatorCodeEqual:
			return truth(left.valueTruth == right.valueTruth)
		case compileTimeIfOperatorCodeNotEqual:
			return truth(left.valueTruth != right.valueTruth)
		}
	case compileTimeIfKindStr:
		switch operator {
		case compileTimeIfOperatorCodeEqual:
			return truth(left.valueUnquotedText == right.valueUnquotedText)
		case compileTimeIfOperatorCodeNotEqual:
			return truth(left.valueUnquotedText != right.valueUnquotedText)
		case compileTimeIfOperatorCodeLess:
			return truth(left.valueUnquotedText < right.valueUnquotedText)
		case compileTimeIfOperatorCodeLessOrEqual:
			return truth(left.valueUnquotedText <= right.valueUnquotedText)
		case compileTimeIfOperatorCodeGreater:
			return truth(left.valueUnquotedText > right.valueUnquotedText)
		case compileTimeIfOperatorCodeGreaterOrEqual:
			return truth(left.valueUnquotedText >= right.valueUnquotedText)
		case compileTimeIfOperatorCodeSum:
			return compileTimeIfValue{valueKind: compileTimeIfKindStr, valueUnquotedText: left.valueUnquotedText + right.valueUnquotedText}, ""
		}
	case compileTimeIfKindInteger:
		a, b := left.valueInteger, right.valueInteger
		switch operator {
		case compileTimeIfOperatorCodeEqual:
			return truth(a == b)
		case compileTimeIfOperatorCodeNotEqual:
			return truth(a != b)
		case compileTimeIfOperatorCodeLess:
			return truth(a < b)
		case compileTimeIfOperatorCodeLessOrEqual:
			return truth(a <= b)
		case compileTimeIfOperatorCodeGreater:
			return truth(a > b)
		case compileTimeIfOperatorCodeGreaterOrEqual:
			return truth(a >= b)
		case compileTimeIfOperatorCodeSum:
			return integer(a + b)
		case compileTimeIfOperatorCodeDifference:
			return integer(a - b)
		case compileTimeIfOperatorCodeProduct:
			return integer(a * b)
		case compileTimeIfOperatorCodeQuotient, compileTimeIfOperatorCodeRemainder:
			if b == 0 {
				return left, "division by zero"
			}
			if operator == compileTimeIfOperatorCodeQuotient {
				return integer(a / b)
			}
			return integer(a % b)
		case compileTimeIfOperatorCodeBitwiseAnd:
			return integer(a & b)
		case compileTimeIfOperatorCodeBitwiseOr:
			return integer(a | b)
		case compileTimeIfOperatorCodeBitwiseXor:
			return integer(a ^ b)
		case compileTimeIfOperatorCodeBitClear:
			return integer(a &^ b)
		case compileTimeIfOperatorCodeLeftShift, compileTimeIfOperatorCodeRightShift:
			if b < 0 {
				return left, "a negative shift count"
			}
			if b > 63 {
				if operator == compileTimeIfOperatorCodeLeftShift {
					return integer(0)
				}
				return integer(a >> 63)
			}
			if operator == compileTimeIfOperatorCodeLeftShift {
				return integer(a << uint(b))
			}
			return integer(a >> uint(b))
		}
	}
	return left, fmt.Sprintf("%s %s %s", compileTimeIfKindNames[left.valueKind], compileTimeIfOperatorTexts[operator], compileTimeIfKindNames[right.valueKind])
}
