package parsing

import (
	"fmt"
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// compileTimeIfReader reads a constant expression from tokens. Bare names
// are the consts of packageName.
type compileTimeIfReader struct {
	pass        *compileTimeIfPass
	tokens      []constToken
	position    int
	packageName ast.CXNameText
}

// peek returns the text of the next token, or "".
func (reader *compileTimeIfReader) peek() string {
	if reader.position < len(reader.tokens) {
		return reader.tokens[reader.position].constTokenText
	}
	return ""
}

// expressionRead reads operators that bind tighter than minimum.
func (reader *compileTimeIfReader) expressionRead(minimum int) (compileTimeIfValue, string) {
	left, problem := reader.unaryRead()
	for problem == "" {
		operator, found := compileTimeIfOperatorCodeFind(reader.peek())
		if !found || compileTimeIfOperatorPrecedences[operator] <= minimum {
			break
		}
		reader.position++
		var right compileTimeIfValue
		right, problem = reader.expressionRead(compileTimeIfOperatorPrecedences[operator])
		if problem == "" {
			left, problem = compileTimeIfBinary(operator, left, right)
		}
	}
	return left, problem
}

// unaryRead reads an operand with its unary operators.
func (reader *compileTimeIfReader) unaryRead() (compileTimeIfValue, string) {
	operator := reader.peek()
	switch operator {
	case "!", "-", "+", "^":
		reader.position++
		operandValue, problem := reader.unaryRead()
		if problem != "" {
			return operandValue, problem
		}
		if operator == "!" {
			if operandValue.valueKind != compileTimeIfKindBool {
				return operandValue, "! of " + compileTimeIfKindNames[operandValue.valueKind]
			}
			operandValue.valueTruth = !operandValue.valueTruth
			return operandValue, ""
		}
		if operandValue.valueKind != compileTimeIfKindInteger {
			return operandValue, operator + " of " + compileTimeIfKindNames[operandValue.valueKind]
		}
		switch operator {
		case "-":
			operandValue.valueInteger = -operandValue.valueInteger
		case "^":
			operandValue.valueInteger = ^operandValue.valueInteger
		}
		return operandValue, ""
	}
	return reader.operandRead()
}

// operandRead reads a literal, a const, a built-in of cx or a parenthesized
// expression.
func (reader *compileTimeIfReader) operandRead() (compileTimeIfValue, string) {
	text := reader.peek()
	if text == "" {
		return compileTimeIfValue{}, "the expression ends early"
	}
	reader.position++
	switch {
	case text == "(":
		parenthesizedValue, problem := reader.expressionRead(0)
		if problem == "" && reader.peek() != ")" {
			problem = "missing )"
		}
		reader.position++
		return parenthesizedValue, problem
	case text == "true" || text == "false":
		return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: text == "true"}, ""
	case text[0] == '"' || text[0] == '`':
		unquoted, err := strconv.Unquote(text)
		if err != nil {
			return compileTimeIfValue{}, "bad string " + text
		}
		return compileTimeIfValue{valueKind: compileTimeIfKindStr, valueUnquotedText: unquoted}, ""
	case text[0] >= '0' && text[0] <= '9' || text[0] == '.':
		return compileTimeIfLiteralInteger(text)
	case !constIdentifier(text):
		return compileTimeIfValue{}, "unexpected " + text
	}
	if reader.peek() == "." && reader.position+1 < len(reader.tokens) {
		member := reader.tokens[reader.position+1].constTokenText
		reader.position += 2
		if text != "cx" {
			return reader.constRead(ast.CXNameText(text), ast.CXNameText(member))
		}
		builtin, found := compileTimeIfBuiltinCodeFind(member)
		if !found {
			return compileTimeIfValue{}, "cx." + member + " is not a built-in constant"
		}
		return reader.builtinRead(builtin)
	}
	return reader.constRead(reader.packageName, ast.CXNameText(text))
}

// builtinRead reads the built-in cx.<name> of builtin, see the Compile-time
// if section of LanguageGuide.md.
func (reader *compileTimeIfReader) builtinRead(builtin compileTimeIfBuiltinCode) (compileTimeIfValue, string) {
	target := reader.pass.program.CxIrState.CxIrStateCompileTarget
	if compileTimeIfBuiltinHostFacts[builtin] && target.CompileTargetHostIndependent {
		return compileTimeIfValue{}, compileTimeIfHostIndependentRefusal(builtin)
	}
	text := func(targetText string) (compileTimeIfValue, string) {
		if targetText == "" {
			return compileTimeIfValue{}, "the caller of the compiler gives no cx." + compileTimeIfBuiltinTexts[builtin]
		}
		return compileTimeIfValue{valueKind: compileTimeIfKindStr, valueUnquotedText: targetText}, ""
	}
	switch builtin {
	case compileTimeIfBuiltinCodeOperatingSystem:
		return text(string(target.CompileTargetOS))
	case compileTimeIfBuiltinCodeArchitecture:
		return text(string(target.CompileTargetArch))
	case compileTimeIfBuiltinCodeExecutor:
		executor := string(target.CompileTargetExecutor)
		if executor == "" {
			executor = "auto"
		}
		return text(executor)
	case compileTimeIfBuiltinCodeHostIndependent:
		return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: target.CompileTargetHostIndependent}, ""
	case compileTimeIfBuiltinCodeVersion:
		return compileTimeIfValue{valueKind: compileTimeIfKindInteger, valueInteger: opcodetable.LanguageVersionCurrent}, ""
	}
	// compileTimeIfBuiltinCodeLibraryEnabled
	if reader.peek() != "(" {
		return compileTimeIfValue{}, "cx.LibraryEnabled takes the name of a library, as cx.LibraryEnabled(\"net\")"
	}
	reader.position++
	argument, problem := reader.expressionRead(0)
	if problem == "" && (reader.peek() != ")" || argument.valueKind != compileTimeIfKindStr) {
		problem = "cx.LibraryEnabled takes one str"
	}
	reader.position++
	if problem != "" {
		return argument, problem
	}
	library, found := opcodetable.LibraryByName(syspackages.PackageLibraryName(argument.valueUnquotedText))
	if !found {
		return argument, fmt.Sprintf("cx.LibraryEnabled(%q) names no library", argument.valueUnquotedText)
	}
	prgrm := reader.pass.program
	enabled := !target.CompileTargetHostIndependent && (prgrm.ProgramLibrariesEnabled[library.LibraryCode] || prgrm.ProgramOperationsEnabled.OpcodeSetLibraryAny(library.LibraryCode))
	return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: enabled}, ""
}

// constRead returns the value of the const constName of packageName.
func (reader *compileTimeIfReader) constRead(packageName ast.CXNameText, constName ast.CXNameText) (compileTimeIfValue, string) {
	if reader.peek() == "(" {
		return compileTimeIfValue{}, "it calls " + string(constName)
	}
	constant, found := reader.pass.constants[compileTimeIfConstKey{packageName, constName}]
	if !found {
		return compileTimeIfValue{}, string(constName) + " is not a const declared outside #if"
	}
	if constant.constDone {
		return constant.constValue, constant.constProblem
	}
	if constant.constVisited {
		return compileTimeIfValue{}, "the const " + string(constName) + " refers to itself"
	}
	constant.constVisited = true
	if constant.constFloat {
		constant.constProblem = "the const " + string(constName) + " is a float"
	} else {
		inner := compileTimeIfReader{pass: reader.pass, tokens: constant.constTokens, packageName: constant.constPackageName}
		constant.constValue, constant.constProblem = inner.expressionRead(0)
		if constant.constProblem == "" && inner.position < len(inner.tokens) {
			constant.constProblem = "the const " + string(constName) + " is not constant"
		}
	}
	constant.constDone = true
	return constant.constValue, constant.constProblem
}
