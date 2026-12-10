package partialparsing

import (
	"fmt"
	"io"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
)

// VIOLATION: state outside State. Owner: t5-cx-compiler-partialparsing; moves to ParseMng in phase 2.
var CurrentFile ast.SourceFileGid

func (yylex Lexer) Error(e string) {
	if inREPL {
		fmt.Printf("syntax error: %s\n", e)
		yylex.stop()
		return
	}
	// CompileErrorSyntaxText takes the token as Go text.
	tokenText := ""
	switch {
	case yylex.tok.yys == IDENTIFIER:
		tokenText = string(yylex.tok.identifier)
	case yylex.tok.yys == SEMICOLON && yylex.tok.semicolonNewline:
		tokenText = "\n"
	case yylex.tok.yys == SEMICOLON:
		tokenText = ";"
	}
	text := ast.CompileErrorSyntaxText(e, tokenText)
	if yylex.headerLiteral.lexerHeaderLiteralAfter() {
		unexpected, _, _ := strings.Cut(text, ", expected ")
		text = unexpected + ", composite literal in condition must be parenthesized"
	}
	Program.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeSyntax, CurrentFile, yylex.tok.line, yylex.tok.column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(Program, text)})
	yylex.stop()
}

func (yylex *Lexer) Stop() {
	yylex.stop()
}

func (yylex *Lexer) Lex(lval *yySymType) int {
	if yylex.tok != nil {
		yylex.tokenBeforeLast = yylex.tokenBefore
		yylex.tokenBefore = lexerToken{lexerTokenKind: yylex.tok.yys, lexerTokenLine: yylex.tok.line, lexerTokenColumn: yylex.tok.column}
	}
	yylex.next()
	yylex.headerLiteral.lexerHeaderLiteralNext(yylex.tok.yys, yylex.tokenBefore.lexerTokenKind, yylex.tok.line)
	lval.scancopy(yylex.tok)
	lineNo = lval.line
	Program.CXProgramCompileErrorTokenSet(CurrentFile, lval.line, lval.column)
	return lval.yys
}

func LexerNew(rdr io.Reader) *Lexer {
	lx := &Lexer{}
	lx.init(rdr, func(l, c int, problem lexerProblemText) {
		// The REPL recovers this panic and keeps going.
		if ast.InREPL {
			panic(fmt.Sprintf("[%d:%d] %s\n", l, c, problem))
		}
		Program.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeText, CurrentFile, l, c, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(Program, problem)})
	})
	return lx
}

func (lval *yySymType) scancopy(tok *yySymType) {
	lval.argument = tok.argument
	lval.arguments = tok.arguments
	lval.bool = tok.bool
	lval.expression = tok.expression
	lval.expressions = tok.expressions
	lval.f32 = tok.f32
	lval.f64 = tok.f64
	lval.i = tok.i
	lval.i16 = tok.i16
	lval.i32 = tok.i32
	lval.i64 = tok.i64
	lval.i8 = tok.i8
	lval.ints = tok.ints
	lval.line = tok.line
	lval.column = tok.column
	lval.identifier = tok.identifier
	lval.importPath = tok.importPath
	lval.semicolonNewline = tok.semicolonNewline
	lval.ui16 = tok.ui16
	lval.ui32 = tok.ui32
	lval.ui64 = tok.ui64
	lval.ui8 = tok.ui8
	lval.yys = tok.yys
}

// lexerToken is the kind and position of a token the lexer read.
type lexerToken struct {
	lexerTokenKind   int
	lexerTokenLine   int
	lexerTokenColumn int
}

// varValueRead records the value of var g = value that starts at line and
// column, and returns its index in the values of the lexer. The parser has
// read the token after the value, where the value ends.
func varValueRead(yylex yyLexer, line int, column int) int {
	lexer := yylex.(*Lexer)
	lexer.varValues = append(lexer.varValues, astbuild.GlobalValue{
		GlobalValueType:        varValueLiteralType(lexer, line, column),
		GlobalValueStartLine:   line,
		GlobalValueStartColumn: column,
		GlobalValueEndLine:     lexer.tok.line,
		GlobalValueEndColumn:   lexer.tok.column,
	})
	return len(lexer.varValues) - 1
}

// varValueLiteralType is the type of the value of var g = value that starts
// at line and column when it is a literal or a negated number literal, and
// types.UNDEFINED otherwise.
func varValueLiteralType(lexer *Lexer, line int, column int) valuetypes.Code {
	last := lexer.tokenBefore
	if last.lexerTokenLine == line && last.lexerTokenColumn == column {
		return varLiteralTokenType(last.lexerTokenKind)
	}
	sign := lexer.tokenBeforeLast
	code := varLiteralTokenType(last.lexerTokenKind)
	if sign.lexerTokenLine == line && sign.lexerTokenColumn == column && (sign.lexerTokenKind == SUB_OP || sign.lexerTokenKind == ADD_OP) && code != valuetypes.STR && code != valuetypes.BOOL {
		return code
	}
	return valuetypes.UNDEFINED
}

// varLiteralTokenType is the type of a literal token, as pass two writes it.
func varLiteralTokenType(kind int) valuetypes.Code {
	switch kind {
	case STRING_LITERAL:
		return valuetypes.STR
	case BOOLEAN_LITERAL:
		return valuetypes.BOOL
	case BYTE_LITERAL:
		return valuetypes.I8
	case SHORT_LITERAL:
		return valuetypes.I16
	case INT_LITERAL:
		return valuetypes.I32
	case LONG_LITERAL:
		return valuetypes.I64
	case UNSIGNED_BYTE_LITERAL:
		return valuetypes.UI8
	case UNSIGNED_SHORT_LITERAL:
		return valuetypes.UI16
	case UNSIGNED_INT_LITERAL:
		return valuetypes.UI32
	case UNSIGNED_LONG_LITERAL:
		return valuetypes.UI64
	case FLOAT_LITERAL:
		return valuetypes.F32
	case DOUBLE_LITERAL:
		return valuetypes.F64
	}
	return valuetypes.UNDEFINED
}

// varValues returns the values var_values holds the indexes of.
func varValues(yylex yyLexer, indexes []int) []astbuild.GlobalValue {
	lexer := yylex.(*Lexer)
	globalValues := make([]astbuild.GlobalValue, len(indexes))
	for i, index := range indexes {
		globalValues[i] = lexer.varValues[index]
	}
	return globalValues
}

// varNamesRelease releases the names of a local var spec, which pass one
// does not declare.
func varNamesRelease(names []*ast.CXArgument) {
	for _, argument := range names {
		Program.CXArgBuilderRelease(argument)
	}
}

// lexerHeaderLiteral follows the braces that open after if T or for T, where
// T is an identifier, to tell whether a token comes right after their
// closing brace, as . does in if T{a: 1}.a == 1 {.
type lexerHeaderLiteral struct {
	lexerHeaderLiteralHeader  bool
	lexerHeaderLiteralLine    int
	lexerHeaderLiteralNesting int
	lexerHeaderLiteralBraces  int
	lexerHeaderLiteralClosing bool
	lexerHeaderLiteralClosed  bool
}

// lexerHeaderLiteralNext follows the token kind at line, read after the token
// before. A literal ends on the line of its if or for.
func (header *lexerHeaderLiteral) lexerHeaderLiteralNext(kind int, before int, line int) {
	header.lexerHeaderLiteralClosed = header.lexerHeaderLiteralClosing
	header.lexerHeaderLiteralClosing = false
	switch {
	case kind == IF || kind == FOR:
		*header = lexerHeaderLiteral{lexerHeaderLiteralHeader: true, lexerHeaderLiteralLine: line}
	case header.lexerHeaderLiteralBraces > 0:
		switch kind {
		case LBRACE:
			header.lexerHeaderLiteralBraces++
		case RBRACE:
			header.lexerHeaderLiteralBraces--
			header.lexerHeaderLiteralClosing = header.lexerHeaderLiteralBraces == 0 && line == header.lexerHeaderLiteralLine
		}
	case header.lexerHeaderLiteralHeader:
		switch kind {
		case LPAREN, LBRACK:
			header.lexerHeaderLiteralNesting++
		case RPAREN, RBRACK:
			header.lexerHeaderLiteralNesting--
		case LBRACE:
			if header.lexerHeaderLiteralNesting == 0 {
				header.lexerHeaderLiteralHeader = false
				if before == IDENTIFIER {
					header.lexerHeaderLiteralBraces = 1
				}
			}
		}
	}
}

// lexerHeaderLiteralAfter reports whether the token is right after the
// closing brace of if T {...} or for T {...}.
func (header lexerHeaderLiteral) lexerHeaderLiteralAfter() bool {
	return header.lexerHeaderLiteralClosed
}
