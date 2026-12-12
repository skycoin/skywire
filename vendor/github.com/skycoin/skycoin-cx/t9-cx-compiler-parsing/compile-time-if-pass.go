package parsing

import (
	"strings"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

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
// is not evaluated: it may not read a fact of the host in a host independent
// program.
func (pass *compileTimeIfPass) conditionCheckUntaken(condition [2]int) {
	if !pass.program.CxIrState.CxIrStateCompileTarget.CompileTargetHostIndependent {
		return
	}
	for i := condition[0]; i+2 < condition[1]; i++ {
		if pass.tokens[i].constTokenText != "cx" || pass.tokens[i+1].constTokenText != "." {
			continue
		}
		if builtin, found := compileTimeIfBuiltinCodeFind(pass.tokens[i+2].constTokenText); found && compileTimeIfBuiltinHostFacts[builtin] {
			pass.errorAt(pass.tokens[i].constTokenStart, compileTimeIfHostIndependentRefusal(builtin))
		}
	}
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
