package repl

import (
	"regexp"
	"strings"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// sessionSourceFileNames and sessionSourceFileTexts are the files the cx
// command compiled before the REPL starts.
// VIOLATION: state outside State. Owner: t10-cx-tools-repl; moves to ReplMng in phase 2.
var sessionSourceFileNames []ast.CXSourceFilePathText
var sessionSourceFileTexts []string

// SessionSourceFilesSet gives the REPL the files the cx command compiled, so
// the lines typed at it compile and run together with them.
func SessionSourceFilesSet(fileNames []ast.CXSourceFilePathText, fileTexts []string) {
	sessionSourceFileNames, sessionSourceFileTexts = fileNames, fileTexts
}

// sessionReplFileName names the source the REPL builds from the lines typed
// at it, in compile errors and call stacks.
const sessionReplFileName ast.CXSourceFilePathText = "repl"

// sessionDeclarationKeywordPattern matches input that declares something at
// the top level even while a function is selected.
var sessionDeclarationKeywordPattern = regexp.MustCompile(`^\s*(func|type|import|package)\b`)

// sessionFunctionSelectPattern matches the command ":func name", with an
// optional brace.
var sessionFunctionSelectPattern = regexp.MustCompile(`^:func\s+([_a-zA-Z]\w*)\s*\{?\s*$`)

// sessionSource is the program a REPL session builds. The REPL compiles all
// of it and runs it after every line, and prints what the run printed after
// what the run before it printed.
type sessionSource struct {
	sessionSourceTexts []string
	sessionSourceNames []ast.CXSourceFilePathText
	sessionOutputText  string
}

// sessionStart returns the session of the files the cx command compiled and
// a source of its own last, which declares main when no file does.
func sessionStart() *sessionSource {
	session := &sessionSource{
		sessionSourceTexts: append(append([]string(nil), sessionSourceFileTexts...), "package main\n"),
		sessionSourceNames: append(append([]ast.CXSourceFilePathText(nil), sessionSourceFileNames...), sessionReplFileName),
	}
	if _, _, found := session.sessionFunctionBodyEndFind("main"); !found {
		session.sessionSourceTexts[len(session.sessionSourceTexts)-1] += "func main() {\n}\n"
	}
	return session
}

// sessionSourceBlank returns text with the contents of strings and comments
// replaced by spaces, so that braces in them are not counted. It reports
// false for a string or block comment that is not closed.
func sessionSourceBlank(text string) (blank []byte, closed bool) {
	blank = []byte(text)
	// openDelimiter is the quote of an open string, '/' in a line comment
	// and '*' in a block comment.
	var openDelimiter byte
	for offset := 0; offset < len(blank); offset++ {
		character, next := blank[offset], byte(0)
		if offset+1 < len(blank) {
			next = blank[offset+1]
		}
		switch {
		case openDelimiter == 0 && (character == '"' || character == '`'):
			openDelimiter = character
			continue
		case openDelimiter == 0 && character == '/' && (next == '/' || next == '*'):
			openDelimiter = next
			blank[offset], blank[offset+1] = ' ', ' '
			offset++
			continue
		case openDelimiter == 0:
			continue
		case openDelimiter == character && (character == '"' || character == '`'):
			openDelimiter = 0
			continue
		case openDelimiter == '"' && character == '\\' && next != 0 && next != '\n':
			blank[offset] = ' '
			offset++
		case openDelimiter == '"' && character == '\n':
			return nil, false
		case openDelimiter == '/' && character == '\n':
			openDelimiter = 0
			continue
		case openDelimiter == '*' && character == '*' && next == '/':
			blank[offset] = ' '
			offset++
			openDelimiter = 0
		}
		if blank[offset] != '\n' {
			blank[offset] = ' '
		}
	}
	return blank, openDelimiter == 0 || openDelimiter == '/'
}

// sessionInputBraceDepth returns how many braces of input are still open.
// The REPL reads more lines until none is, or a string is not closed,
// which the compiler then reports.
func sessionInputBraceDepth(input string) int {
	blank, closed := sessionSourceBlank(input)
	if !closed {
		return 0
	}
	depth := 0
	for _, character := range blank {
		switch character {
		case '{':
			depth++
		case '}':
			depth--
		}
	}
	return depth
}

// sessionFunctionBodyEndFind returns the source and the offset of the brace
// that closes the body of the function functionName.
func (session *sessionSource) sessionFunctionBodyEndFind(functionName ast.CXNameText) (sourceIndex int, braceOffset int, found bool) {
	declarationPattern := regexp.MustCompile(`(?m)^\s*func\s+` + regexp.QuoteMeta(string(functionName)) + `\s*\(`)
	for sourceIndex, text := range session.sessionSourceTexts {
		blank, closed := sessionSourceBlank(text)
		if !closed {
			continue
		}
		declaration := declarationPattern.FindIndex(blank)
		if declaration == nil {
			continue
		}
		depth := 0
		for offset := declaration[1]; offset < len(blank); offset++ {
			switch blank[offset] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return sourceIndex, offset, true
				}
			}
		}
	}
	return 0, 0, false
}

// sessionRun compiles and runs sourceTexts, or prints their syntax tree when
// printTree is set. It keeps them as the session when they succeed, and
// returns what the run printed after what the run before it printed.
func (session *sessionSource) sessionRun(sourceTexts []string, printTree bool) string {
	outputText, succeeded := programEvaluateTimed(sourceTexts, session.sessionSourceNames, printTree)
	if printTree {
		return outputText
	}
	newOutputText := outputText
	if strings.HasPrefix(outputText, session.sessionOutputText) {
		newOutputText = outputText[len(session.sessionOutputText):]
	}
	if succeeded {
		session.sessionSourceTexts, session.sessionOutputText = sourceTexts, outputText
	} else if !strings.HasSuffix(newOutputText, "\n") {
		newOutputText += "\n"
	}
	return newOutputText
}

// sessionInputRun adds input to the session and returns what the REPL prints
// for it. A statement goes at the end of the selected function, and anything
// else is a declaration at the end of the REPL's own source. ":func name"
// selects a function and ":dp" or ":dProgram" prints the syntax tree.
func (session *sessionSource) sessionInputRun(input string) string {
	command := strings.TrimSpace(input)
	switch {
	case command == "":
		return ""
	case command == ":dp" || command == ":dProgram":
		return session.sessionRun(session.sessionSourceTexts, true)
	case strings.HasPrefix(command, ":func"):
		match := sessionFunctionSelectPattern.FindStringSubmatch(command)
		if match == nil {
			return "usage: :func name\n"
		}
		if _, _, found := session.sessionFunctionBodyEndFind(ast.CXNameText(match[1])); !found {
			return "function " + match[1] + " is not declared\n"
		}
		TargetFunctionName = ast.CXNameText(match[1])
		return ""
	case strings.HasPrefix(command, ":"):
		return "unknown command " + command + "\n"
	}

	sourceTexts := append([]string(nil), session.sessionSourceTexts...)
	if TargetFunctionName != "" && !sessionDeclarationKeywordPattern.MatchString(input) {
		sourceIndex, braceOffset, found := session.sessionFunctionBodyEndFind(TargetFunctionName)
		if !found {
			return "function " + string(TargetFunctionName) + " is not declared\n"
		}
		text := sourceTexts[sourceIndex]
		sourceTexts[sourceIndex] = text[:braceOffset] + "\n" + input + "\n" + text[braceOffset:]
	} else {
		sourceTexts[len(sourceTexts)-1] += input + "\n"
	}
	return session.sessionRun(sourceTexts, false)
}
