package parsing

import (
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// compileTimeIfKind is the type of a value a compile-time condition computes.
type compileTimeIfKind int

const (
	compileTimeIfKindBool compileTimeIfKind = iota
	compileTimeIfKindInteger
	compileTimeIfKindStr
)

// compileTimeIfKindNames names each kind in errors.
var compileTimeIfKindNames = [...]string{"bool", "integer", "str"}

// compileTimeIfValue is a value of a compile-time condition. Integers of
// every type are compared by value, as untyped constants of Go are.
type compileTimeIfValue struct {
	valueKind         compileTimeIfKind
	valueTruth        bool
	valueInteger      int64
	valueUnquotedText string
}

// compileTimeIfConst is a package-level const a condition may read, with the
// tokens of its value after constDeclarationsExpand.
type compileTimeIfConst struct {
	constPackageName ast.CXNameText
	constFloat       bool
	constTokens      []constToken
	constVisited     bool
	constDone        bool
	constValue       compileTimeIfValue
	constProblem     string
}

// compileTimeIfConstKey is the package and the name of a const a condition
// may read.
type compileTimeIfConstKey struct {
	constKeyPackageName ast.CXNameText
	constKeyConstName   ast.CXNameText
}

// compileTimeIfBuiltinCode is a built-in constant cx.<name> of a condition,
// see the Compile-time if section of LanguageGuide.md.
type compileTimeIfBuiltinCode int32

const (
	compileTimeIfBuiltinCodeOperatingSystem compileTimeIfBuiltinCode = iota
	compileTimeIfBuiltinCodeArchitecture
	compileTimeIfBuiltinCodeExecutor
	compileTimeIfBuiltinCodeChainMode
	compileTimeIfBuiltinCodeVersion
	compileTimeIfBuiltinCodeLibraryEnabled
	compileTimeIfBuiltinCodeCount
)

// compileTimeIfBuiltinTexts is the name a program writes after cx. for each
// built-in.
var compileTimeIfBuiltinTexts = [compileTimeIfBuiltinCodeCount]string{"OS", "ARCH", "Executor", "ChainMode", "Version", "LibraryEnabled"}

// compileTimeIfBuiltinHostFacts are the built-ins whose value depends on the
// host or the build, which a chain program may not read.
var compileTimeIfBuiltinHostFacts = [compileTimeIfBuiltinCodeCount]bool{
	compileTimeIfBuiltinCodeOperatingSystem: true,
	compileTimeIfBuiltinCodeArchitecture:    true,
	compileTimeIfBuiltinCodeExecutor:        true,
}

// compileTimeIfBuiltinCodeFind returns the built-in named builtinText.
func compileTimeIfBuiltinCodeFind(builtinText string) (compileTimeIfBuiltinCode, bool) {
	for code, text := range compileTimeIfBuiltinTexts {
		if text == builtinText {
			return compileTimeIfBuiltinCode(code), true
		}
	}
	return 0, false
}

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

// compileTimeIfOperatorTexts is how a program writes each binary operator.
var compileTimeIfOperatorTexts = [compileTimeIfOperatorCodeCount]string{"||", "&&", "==", "!=", "<", "<=", ">", ">=", "+", "-", "|", "^", "*", "/", "%", "<<", ">>", "&", "&^"}

// compileTimeIfOperatorPrecedences is the binding of each binary operator, as
// in Go (https://go.dev/ref/spec#Operator_precedence).
var compileTimeIfOperatorPrecedences = [compileTimeIfOperatorCodeCount]int{1, 2, 3, 3, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 5, 5, 5}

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

// compileTimeIfPass removes the compile-time #if of one source file.
type compileTimeIfPass struct {
	program     *ast.CXProgram
	file        ast.SourceFileGid
	source      string
	tokens      []constToken
	output      []byte
	packageName ast.CXNameText
	constants   map[compileTimeIfConstKey]*compileTimeIfConst
	failed      bool
}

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

// compileTimeIfConstSpecRead adds the names of one const spec to constants.
func compileTimeIfConstSpecRead(constants map[compileTimeIfConstKey]*compileTimeIfConst, packageName ast.CXNameText, spec []constToken) {
	var names []ast.CXNameText
	i := 0
	for i < len(spec) && constIdentifier(spec[i].constTokenText) {
		names = append(names, ast.CXNameText(spec[i].constTokenText))
		i++
		if i < len(spec) && spec[i].constTokenText == "," {
			i++
			continue
		}
		break
	}
	assign := i
	for assign < len(spec) && spec[assign].constTokenText != "=" {
		assign++
	}
	if assign == len(spec) {
		return
	}
	typeName := strings.TrimSpace(constTokensText(spec, i, assign))
	var values [][]constToken
	start, depth := assign+1, 0
	for j := assign + 1; j <= len(spec); j++ {
		if j < len(spec) {
			switch spec[j].constTokenText {
			case "(", "[", "{":
				depth++
				continue
			case ")", "]", "}":
				depth--
				continue
			}
			if depth != 0 || spec[j].constTokenText != "," {
				continue
			}
		}
		values = append(values, spec[start:j])
		start = j + 1
	}
	for index, constName := range names {
		if index < len(values) {
			constants[compileTimeIfConstKey{packageName, constName}] = &compileTimeIfConst{constPackageName: packageName, constFloat: typeName == "f32" || typeName == "f64", constTokens: values[index]}
		}
	}
}

// errorAt records errorText at the position of byte offset of the source.
func (pass *compileTimeIfPass) errorAt(offset int, errorText string) {
	pass.failed = true
	line := 1 + strings.Count(pass.source[:offset], "\n")
	column := offset - strings.LastIndexByte(pass.source[:offset], '\n')
	pass.program.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeText, pass.file, line, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(pass.program, errorText)})
}

// blank turns the source from byte start to end into spaces, keeping newlines.
func (pass *compileTimeIfPass) blank(start int, end int) {
	for i := start; i < end; i++ {
		if pass.output[i] != '\n' && pass.output[i] != '\r' {
			pass.output[i] = ' '
		}
	}
}

// directiveAt says whether a # at token i is followed without space by word.
func (pass *compileTimeIfPass) directiveAt(i int, word string) bool {
	return i+1 < len(pass.tokens) && pass.tokens[i].constTokenText == "#" && pass.tokens[i+1].constTokenText == word && pass.tokens[i+1].constTokenStart == pass.tokens[i].constTokenEnd
}

// regionScan resolves the #if directives of tokens from start to end. A
// region not taken is already blank, and its directives are only checked.
func (pass *compileTimeIfPass) regionScan(start int, end int, taken bool) {
	for i := start; i < end; i++ {
		switch {
		case pass.directiveAt(i, "if"):
			i = pass.directiveResolve(i, end, taken) - 1
		case pass.directiveAt(i, "else"):
			pass.errorAt(pass.tokens[i].constTokenStart, "#else without #if before it")
			i++
		}
	}
}

// compileTimeIfBranch is one branch of an #if: the tokens of its condition,
// none for #else, and its braces.
type compileTimeIfBranch struct {
	branchCondition [2]int
	branchOpen      int
	branchClose     int
}

// directiveResolve reads the #if, #else if and #else branches that start at
// token i, keeps the first branch whose condition holds and returns the
// token after the last branch.
func (pass *compileTimeIfPass) directiveResolve(i int, end int, taken bool) int {
	var branches []compileTimeIfBranch
	directive := i
	for {
		conditionStart := directive + 2
		if pass.tokens[directive+1].constTokenText == "else" {
			if conditionStart < end && pass.tokens[conditionStart].constTokenText == "if" {
				conditionStart++
			} else {
				conditionStart = -1
			}
		}
		branch, next, ok := pass.branchRead(directive, conditionStart, end)
		if !ok {
			return next
		}
		branches = append(branches, branch)
		if conditionStart < 0 {
			break
		}
		after := branch.branchClose + 1
		lineEnd := after
		for lineEnd < end && pass.tokens[lineEnd].constTokenNewline {
			lineEnd++
		}
		if pass.directiveAt(lineEnd, "else") && lineEnd != after {
			pass.errorAt(pass.tokens[lineEnd].constTokenStart, "#else must be on the line of the } before it")
		}
		if !pass.directiveAt(lineEnd, "else") {
			break
		}
		directive = lineEnd
	}
	chosen := -1
	for index, branch := range branches {
		if branch.branchCondition[0] < 0 {
			if chosen < 0 && taken {
				chosen = index
			}
			continue
		}
		if !taken {
			pass.conditionCheckUntaken(branch.branchCondition)
			continue
		}
		if pass.conditionEvaluate(branch.branchCondition) && chosen < 0 {
			chosen = index
		}
	}
	if pass.failed {
		chosen = -1
	}
	last := branches[len(branches)-1]
	if chosen < 0 {
		pass.blank(pass.tokens[i].constTokenStart, pass.tokens[last.branchClose].constTokenEnd)
		for _, branch := range branches {
			pass.regionScan(branch.branchOpen+1, branch.branchClose, false)
		}
		return last.branchClose + 1
	}
	kept := branches[chosen]
	pass.blank(pass.tokens[i].constTokenStart, pass.tokens[kept.branchOpen].constTokenEnd)
	pass.blank(pass.tokens[kept.branchClose].constTokenStart, pass.tokens[last.branchClose].constTokenEnd)
	for index, branch := range branches {
		pass.regionScan(branch.branchOpen+1, branch.branchClose, index == chosen)
	}
	return last.branchClose + 1
}

// branchRead reads the branch whose directive starts at token directive and
// whose condition starts at conditionStart, -1 for #else.
func (pass *compileTimeIfPass) branchRead(directive int, conditionStart int, end int) (compileTimeIfBranch, int, bool) {
	branch := compileTimeIfBranch{branchCondition: [2]int{-1, -1}}
	open := directive + 2
	if conditionStart >= 0 {
		open = conditionStart
		depth := 0
		for open < end && (depth > 0 || pass.tokens[open].constTokenText != "{") {
			switch pass.tokens[open].constTokenText {
			case "(", "[":
				depth++
			case ")", "]":
				depth--
			case "}", ";":
				open = end
				continue
			}
			open++
		}
		if open >= end || open == conditionStart {
			pass.errorAt(pass.tokens[directive].constTokenStart, "#if needs a condition and then {")
			return branch, min(directive+2, end), false
		}
		branch.branchCondition = [2]int{conditionStart, open}
	} else if open >= end || pass.tokens[open].constTokenText != "{" {
		pass.errorAt(pass.tokens[directive].constTokenStart, "#else needs { or if after it")
		return branch, min(directive+2, end), false
	}
	branch.branchOpen = open
	closing, ok := pass.braceMatch(open, end)
	if !ok {
		return branch, end, false
	}
	branch.branchClose = closing
	return branch, closing + 1, true
}

// braceMatch returns the } that closes the { at token open. The brackets
// between them must nest and every string must end.
func (pass *compileTimeIfPass) braceMatch(open int, end int) (int, bool) {
	closers := map[string]string{"{": "}", "(": ")", "[": "]"}
	var stack []string
	for i := open; i < end; i++ {
		text := pass.tokens[i].constTokenText
		switch text {
		case "{", "(", "[":
			stack = append(stack, closers[text])
		case "}", ")", "]":
			if len(stack) == 0 || stack[len(stack)-1] != text {
				pass.errorAt(pass.tokens[i].constTokenStart, "unexpected "+text+" in the branch of #if")
				return i, false
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return i, true
			}
		default:
			if quote := text[0]; (quote == '"' || quote == '`' || quote == '\'') && (len(text) < 2 || text[len(text)-1] != quote) {
				pass.errorAt(pass.tokens[i].constTokenStart, "a string in the branch of #if does not end")
				return i, false
			}
		}
	}
	pass.errorAt(pass.tokens[open].constTokenStart, "the { of #if is not closed")
	return end, false
}

// conditionCheckUntaken checks a condition inside a branch not taken, which
// is not evaluated: it may not read a fact of the host in a chain program.
func (pass *compileTimeIfPass) conditionCheckUntaken(condition [2]int) {
	if !pass.program.CxIrState.CxIrStateCompileTarget.CompileTargetChain {
		return
	}
	for i := condition[0]; i+2 < condition[1]; i++ {
		if pass.tokens[i].constTokenText != "cx" || pass.tokens[i+1].constTokenText != "." {
			continue
		}
		if builtin, found := compileTimeIfBuiltinCodeFind(pass.tokens[i+2].constTokenText); found && compileTimeIfBuiltinHostFacts[builtin] {
			pass.errorAt(pass.tokens[i].constTokenStart, compileTimeIfChainRefusal(builtin))
		}
	}
}

// compileTimeIfChainRefusal is the error of a host fact in a chain program.
func compileTimeIfChainRefusal(builtin compileTimeIfBuiltinCode) string {
	return "a chain program cannot read cx." + compileTimeIfBuiltinTexts[builtin] + " in #if, which depends on the host, as every node must compile the same program"
}

// conditionEvaluate returns the value of the condition of tokens, which
// must be a constant bool. It records an error and returns false otherwise.
func (pass *compileTimeIfPass) conditionEvaluate(condition [2]int) bool {
	reader := compileTimeIfReader{pass: pass, packageName: pass.packageName}
	for _, token := range pass.tokens[condition[0]:condition[1]] {
		if !token.constTokenNewline {
			reader.tokens = append(reader.tokens, token)
		}
	}
	conditionValue, problem := reader.expressionRead(0)
	if problem == "" && reader.position < len(reader.tokens) {
		problem = "unexpected " + reader.tokens[reader.position].constTokenText
	}
	if problem == "" && conditionValue.valueKind != compileTimeIfKindBool {
		problem = "it is " + compileTimeIfKindNames[conditionValue.valueKind] + ", not bool"
	}
	if problem != "" {
		pass.errorAt(pass.tokens[condition[0]].constTokenStart, "the condition of #if is not constant: "+problem)
		return false
	}
	return conditionValue.valueTruth
}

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
	if compileTimeIfBuiltinHostFacts[builtin] && target.CompileTargetChain {
		return compileTimeIfValue{}, compileTimeIfChainRefusal(builtin)
	}
	text := func(targetText string, fallback string) (compileTimeIfValue, string) {
		if targetText == "" {
			targetText = fallback
		}
		return compileTimeIfValue{valueKind: compileTimeIfKindStr, valueUnquotedText: targetText}, ""
	}
	switch builtin {
	case compileTimeIfBuiltinCodeOperatingSystem:
		return text(string(target.CompileTargetOS), runtime.GOOS)
	case compileTimeIfBuiltinCodeArchitecture:
		return text(string(target.CompileTargetArch), runtime.GOARCH)
	case compileTimeIfBuiltinCodeExecutor:
		return text(string(target.CompileTargetExecutor), "auto")
	case compileTimeIfBuiltinCodeChainMode:
		return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: target.CompileTargetChain}, ""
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
	enabled := !target.CompileTargetChain && (prgrm.ProgramLibrariesEnabled[library.LibraryCode] || prgrm.ProgramOperationsEnabled.OpcodeSetLibraryAny(library.LibraryCode))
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
