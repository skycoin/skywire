package parsing

import (
	"fmt"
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
	valueKind    compileTimeIfKind
	valueTruth   bool
	valueInteger int64
	valueText    string
}

// compileTimeIfConst is a package-level const a condition may read, with the
// tokens of its value after constDeclarationsExpand.
type compileTimeIfConst struct {
	constPackage string
	constType    string
	constTokens  []constToken
	constVisited bool
	constDone    bool
	constValue   compileTimeIfValue
	constProblem string
}

// compileTimeIfHostFacts are the built-ins whose value depends on the host
// or the build, which a chain program may not read.
var compileTimeIfHostFacts = map[string]bool{"OS": true, "ARCH": true, "Executor": true}

// compileTimeIfPass removes the compile-time #if of one source file.
type compileTimeIfPass struct {
	program     *ast.CXProgram
	file        ast.SourceFileGid
	source      string
	tokens      []constToken
	output      []byte
	packageName string
	constants   map[string]*compileTimeIfConst
	failed      bool
}

// compileTimeIfExpand returns sources with every compile-time #if resolved.
// The directives and the branches not taken become spaces and the newlines
// stay, so the taken code is where it was and compiles as if written plainly.
// It records an error for each bad directive and returns false after one.
func compileTimeIfExpand(prgrm *ast.CXProgram, sources []string, fileNames []string) ([]string, bool) {
	var constants map[string]*compileTimeIfConst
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
			pass.file = prgrm.CXProgramSourceFileIntern(ast.CXSourceFilePathText(fileNames[i]))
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
func compileTimeIfPackageName(tokens []constToken) string {
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].constTokenText == "package" {
			return tokens[i+1].constTokenText
		}
	}
	return ""
}

// compileTimeIfConstantsRead returns the package-level consts of sources
// outside any #if, keyed by package and name.
func compileTimeIfConstantsRead(sources []string) map[string]*compileTimeIfConst {
	constants := map[string]*compileTimeIfConst{}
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
func compileTimeIfConstSpecRead(constants map[string]*compileTimeIfConst, packageName string, spec []constToken) {
	var names []string
	i := 0
	for i < len(spec) && constIdentifier(spec[i].constTokenText) {
		names = append(names, spec[i].constTokenText)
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
	for index, name := range names {
		if index < len(values) {
			constants[packageName+"."+name] = &compileTimeIfConst{constPackage: packageName, constType: typeName, constTokens: values[index]}
		}
	}
}

// errorAt records message at the position of byte offset of the source.
func (pass *compileTimeIfPass) errorAt(offset int, message string) {
	pass.failed = true
	line := 1 + strings.Count(pass.source[:offset], "\n")
	column := offset - strings.LastIndexByte(pass.source[:offset], '\n')
	pass.program.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeText, pass.file, line, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(pass.program, message)})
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
		if pass.tokens[i].constTokenText == "cx" && pass.tokens[i+1].constTokenText == "." && compileTimeIfHostFacts[pass.tokens[i+2].constTokenText] {
			pass.errorAt(pass.tokens[i].constTokenStart, compileTimeIfChainRefusal(pass.tokens[i+2].constTokenText))
		}
	}
}

// compileTimeIfChainRefusal is the error of a host fact in a chain program.
func compileTimeIfChainRefusal(name string) string {
	return "a chain program cannot read cx." + name + " in #if, which depends on the host, as every node must compile the same program"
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
	value, problem := reader.expressionRead(0)
	if problem == "" && reader.position < len(reader.tokens) {
		problem = "unexpected " + reader.tokens[reader.position].constTokenText
	}
	if problem == "" && value.valueKind != compileTimeIfKindBool {
		problem = "it is " + compileTimeIfKindNames[value.valueKind] + ", not bool"
	}
	if problem != "" {
		pass.errorAt(pass.tokens[condition[0]].constTokenStart, "the condition of #if is not constant: "+problem)
		return false
	}
	return value.valueTruth
}

// compileTimeIfReader reads a constant expression from tokens. Bare names
// are the consts of packageName.
type compileTimeIfReader struct {
	pass        *compileTimeIfPass
	tokens      []constToken
	position    int
	packageName string
}

// compileTimeIfPrecedence is the binding of each binary operator, as in Go
// (https://go.dev/ref/spec#Operator_precedence).
var compileTimeIfPrecedence = map[string]int{
	"||": 1, "&&": 2,
	"==": 3, "!=": 3, "<": 3, "<=": 3, ">": 3, ">=": 3,
	"+": 4, "-": 4, "|": 4, "^": 4,
	"*": 5, "/": 5, "%": 5, "<<": 5, ">>": 5, "&": 5, "&^": 5,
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
		operator := reader.peek()
		precedence, found := compileTimeIfPrecedence[operator]
		if !found || precedence <= minimum {
			break
		}
		reader.position++
		var right compileTimeIfValue
		right, problem = reader.expressionRead(precedence)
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
		value, problem := reader.unaryRead()
		if problem != "" {
			return value, problem
		}
		if operator == "!" {
			if value.valueKind != compileTimeIfKindBool {
				return value, "! of " + compileTimeIfKindNames[value.valueKind]
			}
			value.valueTruth = !value.valueTruth
			return value, ""
		}
		if value.valueKind != compileTimeIfKindInteger {
			return value, operator + " of " + compileTimeIfKindNames[value.valueKind]
		}
		switch operator {
		case "-":
			value.valueInteger = -value.valueInteger
		case "^":
			value.valueInteger = ^value.valueInteger
		}
		return value, ""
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
		value, problem := reader.expressionRead(0)
		if problem == "" && reader.peek() != ")" {
			problem = "missing )"
		}
		reader.position++
		return value, problem
	case text == "true" || text == "false":
		return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: text == "true"}, ""
	case text[0] == '"' || text[0] == '`':
		unquoted, err := strconv.Unquote(text)
		if err != nil {
			return compileTimeIfValue{}, "bad string " + text
		}
		return compileTimeIfValue{valueKind: compileTimeIfKindStr, valueText: unquoted}, ""
	case text[0] >= '0' && text[0] <= '9' || text[0] == '.':
		return compileTimeIfLiteralInteger(text)
	case !constIdentifier(text):
		return compileTimeIfValue{}, "unexpected " + text
	}
	if reader.peek() == "." && reader.position+1 < len(reader.tokens) {
		member := reader.tokens[reader.position+1].constTokenText
		reader.position += 2
		if text == "cx" {
			return reader.builtinRead(member)
		}
		return reader.constRead(text, member)
	}
	return reader.constRead(reader.packageName, text)
}

// builtinRead reads the built-in cx.name, see the Compile-time if section
// of LanguageGuide.md.
func (reader *compileTimeIfReader) builtinRead(name string) (compileTimeIfValue, string) {
	target := reader.pass.program.CxIrState.CxIrStateCompileTarget
	if compileTimeIfHostFacts[name] && target.CompileTargetChain {
		return compileTimeIfValue{}, compileTimeIfChainRefusal(name)
	}
	text := func(value string, fallback string) (compileTimeIfValue, string) {
		if value == "" {
			value = fallback
		}
		return compileTimeIfValue{valueKind: compileTimeIfKindStr, valueText: value}, ""
	}
	switch name {
	case "OS":
		return text(string(target.CompileTargetOS), runtime.GOOS)
	case "ARCH":
		return text(string(target.CompileTargetArch), runtime.GOARCH)
	case "Executor":
		return text(string(target.CompileTargetExecutor), "auto")
	case "ChainMode":
		return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: target.CompileTargetChain}, ""
	case "Version":
		return compileTimeIfValue{valueKind: compileTimeIfKindInteger, valueInteger: opcodetable.LanguageVersionCurrent}, ""
	case "LibraryEnabled":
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
		library, found := opcodetable.LibraryByName(syspackages.PackageLibraryName(argument.valueText))
		if !found {
			return argument, fmt.Sprintf("cx.LibraryEnabled(%q) names no library", argument.valueText)
		}
		prgrm := reader.pass.program
		enabled := !target.CompileTargetChain && (prgrm.ProgramLibrariesEnabled[library.LibraryNumber] || prgrm.ProgramOperationsEnabled.OpcodeSetLibraryAny(library.LibraryNumber))
		return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: enabled}, ""
	}
	return compileTimeIfValue{}, "cx." + name + " is not a built-in constant"
}

// constRead returns the value of the const name of packageName.
func (reader *compileTimeIfReader) constRead(packageName string, name string) (compileTimeIfValue, string) {
	if reader.peek() == "(" {
		return compileTimeIfValue{}, "it calls " + name
	}
	constant, found := reader.pass.constants[packageName+"."+name]
	if !found {
		return compileTimeIfValue{}, name + " is not a const declared outside #if"
	}
	if constant.constDone {
		return constant.constValue, constant.constProblem
	}
	if constant.constVisited {
		return compileTimeIfValue{}, "the const " + name + " refers to itself"
	}
	constant.constVisited = true
	if constant.constType == "f32" || constant.constType == "f64" {
		constant.constProblem = "the const " + name + " is a float"
	} else {
		inner := compileTimeIfReader{pass: reader.pass, tokens: constant.constTokens, packageName: constant.constPackage}
		constant.constValue, constant.constProblem = inner.expressionRead(0)
		if constant.constProblem == "" && inner.position < len(inner.tokens) {
			constant.constProblem = "the const " + name + " is not constant"
		}
	}
	constant.constDone = true
	return constant.constValue, constant.constProblem
}

// compileTimeIfLiteralInteger reads an integer literal with or without a
// type suffix. A float literal is refused.
func compileTimeIfLiteralInteger(text string) (compileTimeIfValue, string) {
	value := compileTimeIfValue{valueKind: compileTimeIfKindInteger}
	digits := text
	hex := strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X")
	if !hex && (strings.ContainsAny(text, ".eE") || strings.HasSuffix(text, "D")) {
		return value, "a float " + text + " in #if, which takes integers, bools and strs"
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
	number, err := strconv.ParseUint(digits, 0, 64)
	if err != nil {
		return value, "bad integer " + text
	}
	value.valueInteger = int64(number)
	return value, ""
}

// compileTimeIfBinary applies the binary operator to left and right.
func compileTimeIfBinary(operator string, left compileTimeIfValue, right compileTimeIfValue) (compileTimeIfValue, string) {
	if left.valueKind != right.valueKind {
		return left, fmt.Sprintf("%s %s %s", compileTimeIfKindNames[left.valueKind], operator, compileTimeIfKindNames[right.valueKind])
	}
	truth := func(value bool) (compileTimeIfValue, string) {
		return compileTimeIfValue{valueKind: compileTimeIfKindBool, valueTruth: value}, ""
	}
	integer := func(value int64) (compileTimeIfValue, string) {
		return compileTimeIfValue{valueKind: compileTimeIfKindInteger, valueInteger: value}, ""
	}
	switch left.valueKind {
	case compileTimeIfKindBool:
		switch operator {
		case "&&":
			return truth(left.valueTruth && right.valueTruth)
		case "||":
			return truth(left.valueTruth || right.valueTruth)
		case "==":
			return truth(left.valueTruth == right.valueTruth)
		case "!=":
			return truth(left.valueTruth != right.valueTruth)
		}
	case compileTimeIfKindStr:
		switch operator {
		case "==":
			return truth(left.valueText == right.valueText)
		case "!=":
			return truth(left.valueText != right.valueText)
		case "<":
			return truth(left.valueText < right.valueText)
		case "<=":
			return truth(left.valueText <= right.valueText)
		case ">":
			return truth(left.valueText > right.valueText)
		case ">=":
			return truth(left.valueText >= right.valueText)
		case "+":
			return compileTimeIfValue{valueKind: compileTimeIfKindStr, valueText: left.valueText + right.valueText}, ""
		}
	case compileTimeIfKindInteger:
		a, b := left.valueInteger, right.valueInteger
		switch operator {
		case "==":
			return truth(a == b)
		case "!=":
			return truth(a != b)
		case "<":
			return truth(a < b)
		case "<=":
			return truth(a <= b)
		case ">":
			return truth(a > b)
		case ">=":
			return truth(a >= b)
		case "+":
			return integer(a + b)
		case "-":
			return integer(a - b)
		case "*":
			return integer(a * b)
		case "/", "%":
			if b == 0 {
				return left, "division by zero"
			}
			if operator == "/" {
				return integer(a / b)
			}
			return integer(a % b)
		case "&":
			return integer(a & b)
		case "|":
			return integer(a | b)
		case "^":
			return integer(a ^ b)
		case "&^":
			return integer(a &^ b)
		case "<<", ">>":
			if b < 0 {
				return left, "a negative shift count"
			}
			if b > 63 {
				b = 63
				if operator == "<<" {
					return integer(0)
				}
			}
			if operator == "<<" {
				return integer(a << uint(b))
			}
			return integer(a >> uint(b))
		}
	}
	return left, fmt.Sprintf("%s %s %s", compileTimeIfKindNames[left.valueKind], operator, compileTimeIfKindNames[right.valueKind])
}
