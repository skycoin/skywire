package fullparsing

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

type Lexer struct {
	line, column                       int                  //line and column numbers
	lineText                           ast.CXSourceLineText // text of the current source line
	bufferBegin, bufferRead, bufferEnd int                  //used for buffer mechanics
	buf                                []byte               //buffer
	scan                               io.Reader
	ch                                 rune //most recently read character
	chw                                int  //width of character, in bytes
	errh                               func(l, c int, msg string)
	ioerr                              error
	bsize                              uint //buffer size
	nlsemi                             bool //whether or not newline is SCOLON
	eof                                bool //eof
	colbefore                          bool //used for colon keywords

	// braceDepth counts the braces open, which a global statement needs to be 1.
	braceDepth int

	// tokenKindLast and tokenKindBeforeLast are the kinds of the two tokens
	// before tok, which numberNegated reads.
	tokenKindLast, tokenKindBeforeLast int

	// VIOLATION: pointer at rest; becomes yySymTypeGid in phase 3.
	tok *yySymType //symbol read. soon to be depracated for fully new cxgo
}

const sentinel = utf8.RuneSelf
const LexerBufferMin = 12
const LexerBufferMax = 20
const readCountMax = 10

/* the following code is provided */
func (s *Lexer) init(r io.Reader, errh func(l, c int, msg string)) {
	s.scan = r
	s.line, s.column, s.bufferBegin, s.bufferRead, s.bufferEnd = 0, 1, -1, 0, 0
	s.lineText = ""
	s.buf = make([]byte, 1<<LexerBufferMin)
	s.buf[0] = sentinel
	s.ch = ' '
	s.errh = errh
	s.chw = -1
	s.bsize = LexerBufferMin
}

func (s *Lexer) start() { s.bufferBegin = s.bufferRead - s.chw }
func (s *Lexer) stop() {
	s.bufferBegin = -1
}
func (s *Lexer) segment() []byte {
	return s.buf[s.bufferBegin : s.bufferRead-s.chw]
}

func (s *Lexer) errorf(msg string) {
	s.errh(s.line+1, s.column+1, msg)
	//panic("")
}

func (s *Lexer) rewind() {
	// ok to verify precondition - rewind is rarely called
	if s.bufferBegin < 0 {
		s.errorf("lexer rewind without an active segment")
		return
	}
	s.column -= s.bufferRead - s.bufferBegin
	s.bufferRead = s.bufferBegin
	s.nextch()
}

func (s *Lexer) nextch() {
redo:
	s.column += int(s.chw)

	if s.ch != '\n' {
		s.lineText = s.lineText + ast.CXSourceLineText(string(s.ch))
		s.tok.lineText = s.lineText
	}
	s.tok.lineText = s.lineText

	if s.ch == '\n' {
		s.line++
		s.column = 0

		s.lineText = ""
	}

	//first test for ASCII
	if s.ch = rune(s.buf[s.bufferRead]); s.ch < sentinel {
		s.bufferRead++
		s.chw = 1
		if s.ch == 0 {
			s.errorf("NUL")
			goto redo
		}
		return
	}

	for s.bufferEnd-s.bufferRead < utf8.UTFMax && !utf8.FullRune(s.buf[s.bufferRead:s.bufferEnd]) && s.ioerr == nil {
		s.fill()
	}

	//EOF
	if s.bufferRead == s.bufferEnd || s.ioerr == io.EOF {
		if s.ioerr != io.EOF {
			s.errorf("IO ProgramError: " + s.ioerr.Error())
			s.ioerr = nil
		}
		s.ch = -1
		s.chw = 0
		return
	}

	s.ch, s.chw = utf8.DecodeRune(s.buf[s.bufferRead:s.bufferEnd])
	s.bufferRead += s.chw
	if s.ch == utf8.RuneError && s.chw == 1 {
		s.errorf("invalid UTF-8 encoding!")
		goto redo
	}

	//WATCH OUT FOR BOM
	if s.ch == 0xfeff {
		if s.line > 0 || s.column > 0 {
			s.errorf("invalid UFT-8 byte-order mark in middle of file")
		}
		goto redo
	}
}

func (s *Lexer) fill() {
	b := s.bufferRead
	if s.bufferBegin >= 0 {
		b = s.bufferBegin
		s.bufferBegin = 0
	}
	content := s.buf[b:s.bufferEnd]
	if len(content)*2 > len(s.buf) {
		s.bsize++
		if s.bsize > LexerBufferMax {
			s.bsize = LexerBufferMax
		}
		s.buf = make([]byte, 1<<s.bsize)
		copy(s.buf, content)
	} else if b > 0 {
		copy(s.buf, content)
	}
	s.bufferRead -= b
	s.bufferEnd -= b

	for i := 0; i < readCountMax; i++ {
		var n int
		n, s.ioerr = s.scan.Read(s.buf[s.bufferEnd : len(s.buf)-1])
		if n < 0 {
			// An io.Reader that breaks its contract ends the input.
			n, s.ioerr = 0, io.ErrNoProgress
		}
		if n > 0 || s.ioerr != nil {
			s.bufferEnd += n
			s.buf[s.bufferEnd] = sentinel
			return
		}
	}

	s.buf[s.bufferEnd] = sentinel
	s.ioerr = io.ErrNoProgress
}

func (s *Lexer) next() {
	nlsemi := s.nlsemi
	s.nlsemi = false
	if s.tok != nil {
		s.tokenKindBeforeLast, s.tokenKindLast = s.tokenKindLast, s.tok.yys
	}
	if s.eof {
		s.tok.yys = -1
		return
	}
redonext:
	s.stop()
	s.tokenClear()

	for s.ch == ' ' || s.ch == '\t' || s.ch == '\n' && !nlsemi || s.ch == '\r' {
		s.nextch()
	}
	s.tok.line = s.line + 1
	s.tok.column = s.column + 1

	s.start()

	if runeLetter(s.ch) || s.ch >= utf8.RuneSelf && s.atIdentChar(true) {
		s.nextch()
		s.ident()
		return
	}

	switch s.ch {
	case -1, 0:
		s.eof = true
		s.tok.yys = -1
	case '\n':
		s.nextch()
		if nlsemi {
			s.tok.yys = SEMICOLON
			s.tok.tok = "\n"
		}
		s.nlsemi = false
	case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		s.number(false)
	case '"':
		s.stdString()
	case '`':
		s.rawString()
	case '(':
		s.nextch()
		s.tok.yys = LPAREN
	case ')':
		s.nextch()
		s.nlsemi = true
		s.tok.yys = RPAREN
	case '[':
		s.nextch()
		s.tok.yys = LBRACK
	case ']':
		s.nextch()
		s.nlsemi = true
		s.tok.yys = RBRACK
	case '{':
		s.nextch()
		s.braceDepth++
		s.tok.yys = LBRACE
	case '}':
		s.nextch()
		s.braceDepth--
		s.nlsemi = true
		s.tok.yys = RBRACE
	case ',':
		s.nextch()
		s.tok.yys = COMMA
	case ';':
		s.nextch()
		s.tok.yys = SEMICOLON
		s.tok.tok = ";"
	case ':':
		s.nextch()
		if s.ch == '=' {
			s.nextch()
			s.tok.yys = CASSIGN
			s.tok.tok = ":="
			break
		} else if runeLetter(s.ch) {
			s.colbefore = true
			s.ident() /* might be :ds */
			if !s.colbefore {
				s.rewind()
				s.nextch()
			} else {
				s.colbefore = false
				return
			}
		}
		s.tok.yys = COLON
	case '.':
		s.nextch()
		if runeDecimal(s.ch) {
			s.number(true)
			break
		}
		s.tok.yys = PERIOD
	case '=':
		s.nextch()
		if s.ch == '=' {
			s.nextch()
			s.tok.yys = EQ_OP
			break
		}
		s.tok.yys = ASSIGN
		s.tok.tok = "="
	case '!':
		s.nextch()
		if s.ch == '=' {
			s.nextch()
			s.tok.yys = NE_OP
			break
		}
		s.tok.yys = NEG_OP
		s.tok.tok = "!"
	case '#':
		s.nextch()
		s.tok.yys = INFER
	case '+':
		s.nextch()
		s.tok.yys = ADD_OP
		s.tok.tok = "+"
		if s.ch == '=' {
			s.nextch()
			s.tok.yys = ADD_ASSIGN
			s.tok.tok = "+="
		} else if s.ch == '+' {
			s.nextch()
			s.nlsemi = true
			s.tok.yys = INC_OP
			s.tok.tok = ""
		}
	case '-':
		s.nextch()
		s.tok.yys = SUB_OP
		s.tok.tok = "-"
		if s.ch == '=' {
			s.nextch()
			s.tok.yys = SUB_ASSIGN
			s.tok.tok = "-="
		} else if s.ch == '-' {
			s.nextch()
			s.nlsemi = true
			s.tok.yys = DEC_OP
			s.tok.tok = ""
		}
	case '^':
		s.nextch()
		s.tok.yys = BITXOR_OP
		s.tok.tok = "^"
		if s.ch == '=' {
			s.nextch()
			s.tok.tok = "^="
			s.tok.yys = XOR_ASSIGN
		}
	case '&':
		s.nextch()
		if s.ch == '^' {
			s.nextch()
			s.tok.yys = BITCLEAR_OP
			if s.ch == '=' {
				s.nextch()
				s.tok.yys = ANDNOT_ASSIGN
				s.tok.tok = "&^="
			}
			break
		} else if s.ch == '=' {
			s.nextch()
			s.tok.yys = AND_ASSIGN
			s.tok.tok = "&="
			break
		} else if s.ch == '&' {
			s.nextch()
			s.tok.yys = AND_OP
			break
		}
		s.tok.yys = REF_OP
		s.tok.tok = "&"
	case '*':
		s.nextch()
		if s.ch == '=' {
			s.nextch()
			s.tok.yys = MUL_ASSIGN
			s.tok.tok = "*="
			break
		}
		s.tok.yys = MUL_OP
		s.tok.tok = "*"
	case '/':
		s.nextch()
		if s.ch == '=' {
			s.nextch()
			s.tok.yys = DIV_ASSIGN
			s.tok.tok = "/="
			break
		} else if s.ch == '/' {
			s.nextch()
			s.lineComment()
			goto redonext
		} else if s.ch == '*' {
			s.nextch()
			// A comment holding a newline acts like a newline
			// (https://go.dev/ref/spec#Comments).
			if s.fullComment() && nlsemi {
				s.tok.yys = SEMICOLON
				s.tok.tok = "\n"
				break
			}
			goto redonext
		}
		s.tok.yys = DIV_OP
		s.tok.tok = "/"
	case '%':
		s.nextch()
		if s.ch == '=' {
			s.nextch()
			s.tok.yys = MOD_ASSIGN
			s.tok.tok = "%="
			break
		}
		s.tok.yys = MOD_OP
		s.tok.tok = "%"
	case '|':
		s.nextch()
		if s.ch == '|' {
			s.nextch()
			s.tok.yys = OR_OP
			break
		} else if s.ch == '=' {
			s.nextch()
			s.tok.yys = OR_ASSIGN
			s.tok.tok = "|="
			break
		}
		s.tok.yys = BITOR_OP
	case '>':
		s.nextch()
		if s.ch == '>' {
			s.nextch()
			if s.ch == '=' {
				s.nextch()
				s.tok.yys = RIGHT_ASSIGN
				s.tok.tok = ">>="
				break
			}
			s.tok.yys = RIGHT_OP
			break
		} else if s.ch == '=' {
			s.nextch()
			s.tok.yys = GTEQ_OP
			s.tok.tok = ">="
			break
		}
		s.tok.yys = GT_OP
		s.tok.tok = ">"
	case '<':
		s.nextch()
		if s.ch == '<' {
			s.nextch()
			if s.ch == '=' {
				s.nextch()
				s.tok.yys = LEFT_ASSIGN
				s.tok.tok = "<<="
				break
			}
			s.tok.yys = LEFT_OP
			break
		} else if s.ch == '=' {
			s.nextch()
			s.tok.yys = LTEQ_OP
			s.tok.tok = "<="
			break
		}
		s.tok.yys = LT_OP
		s.tok.tok = "<"
	default:
		s.errorf(fmt.Sprintf("invalid character %#U", s.ch))
		s.nextch()
		goto redonext
	}

	if s.ch == -1 {

		s.eof = true
	}

	//fmt.Printf("%s\n", TokenName(s.tok.yys))
}

func (s *Lexer) ident() {
	// accelerate common case (7bit ASCII)
	for runeLetter(s.ch) || runeDecimal(s.ch) {
		s.nextch()
	}

	// general case
	if s.ch >= utf8.RuneSelf {
		for s.atIdentChar(false) {
			s.nextch()
		}
	}

	// possibly a keyword
	lit := s.segment()
	*s.tok = yySymType{line: s.tok.line, column: s.tok.column, lineText: s.tok.lineText}
	if len(lit) >= 2 {
		if tok := KeywordMap[string(lit)]; tok != 0 {
			switch tok {
			case IDENTIFIER,
				BOOL, STR,
				I8, I16, I32, I64,
				UI8, UI16, UI32, UI64,
				F32, F64, AFF,
				RETURN, BREAK, CONTINUE, BOOLEAN_LITERAL:
				s.nlsemi = true
				s.tok.tok = getTypeName(tok)
			}
			if tok == GLOBAL {
				s.tok.i = s.braceDepth
			}
			s.tok.yys = tok
			if tok == BOOLEAN_LITERAL {
				if string(lit) == "true" {
					s.tok.bool = true
				} else {
					s.tok.bool = false
				}
			}
			return
		} else {
			if s.colbefore {
				/* then it was actually COLON IDENTIFIER. */
				s.colbefore = false
				return
			}
		}
	}

	s.nlsemi = true
	s.tok.yys = IDENTIFIER
	s.tok.tok = string(lit)
}

func getTypeName(tok int) string {
	switch tok {
	case BOOL:
		return "bool"
	case AFF:
		return "aff"
	case F32:
		return "f32"
	case F64:
		return "f64"
	case I8:
		return "i8"
	case I16:
		return "i16"
	case I32:
		return "i32"
	case I64:
		return "i64"
	case UI8:
		return "ui8"
	case UI16:
		return "ui16"
	case UI32:
		return "ui32"
	case UI64:
		return "ui64"
	default:
		return ""
	}
}

func (s *Lexer) atIdentChar(first bool) bool {
	switch {
	case s.ch == -1 || s.ch == 0:
		return false
	case unicode.IsLetter(s.ch) || s.ch == '_':
	case unicode.IsDigit(s.ch) && !first:
		s.errorf(fmt.Sprintf("identifier cannot begin with digit %#U", s.ch))
		return false
	case s.ch >= utf8.RuneSelf:
		s.errorf(fmt.Sprintf("invalid character %#U in identifier", s.ch))
		return false
	default:
		return false
	}
	return true
}

func lower(ch rune) rune       { return ('a' - 'A') | ch } // returns lower-case ch iff ch is ASCII letter
func runeLetter(ch rune) bool  { return 'a' <= lower(ch) && lower(ch) <= 'z' || ch == '_' }
func runeDecimal(ch rune) bool { return '0' <= ch && ch <= '9' }
func runeHex(ch rune) bool     { return '0' <= ch && ch <= '9' || 'a' <= lower(ch) && lower(ch) <= 'f' }

func (s *Lexer) number(seenPoint bool) {
	ok := true
	base := 10        // number base
	prefix := rune(0) // one of 0 (decimal), '0' (0-octal), 'x', 'o', or 'b'
	invalid := -1     // index of invalid digit in literal, or < 0
	kind := yyDefault
	// integer part
	if !seenPoint {
		if s.ch == '0' {
			s.nextch()
			switch lower(s.ch) {
			case 'x':
				s.nextch()
				base, prefix = 16, 'x'
			default:
				base, prefix = 8, '0'
			}
		}
		if base == 16 {
			for runeHex(s.ch) {
				s.nextch()
			}
		} else {
			for runeDecimal(s.ch) {
				s.nextch()
			}
		}
		if s.ch == '.' {
			kind = FLOAT_LITERAL
			if prefix == 'o' || prefix == 'b' {
				s.errorf(fmt.Sprintf("invalid radix point in %s literal", baseName(base)))
				ok = false
			}
			s.nextch()
			seenPoint = true
		}
	}

	// fractional part
	if seenPoint {
		kind = FLOAT_LITERAL
		if base == 16 {
			for runeHex(s.ch) {
				s.nextch()
			}
		} else {
			for runeDecimal(s.ch) {
				s.nextch()
			}
		}
	}

	// exponent
	if e := lower(s.ch); e == 'e' || e == 'p' {
		if ok {
			switch {
			case e == 'e' && prefix != 0 && prefix != '0':
				s.errorf(fmt.Sprintf("%q exponent requires decimal mantissa", s.ch))
				ok = false
			case e == 'p' && prefix != 'x':
				s.errorf(fmt.Sprintf("%q exponent requires hexadecimal mantissa", s.ch))
				ok = false
			}
		}
		s.nextch()
		kind = FLOAT_LITERAL
		if s.ch == '+' || s.ch == '-' {
			s.nextch()
		}
		if base == 16 {
			for runeHex(s.ch) {
				s.nextch()
			}
		} else {
			for runeDecimal(s.ch) {
				s.nextch()
			}
		}
	} else if prefix == 'x' && kind == FLOAT_LITERAL && ok {
		s.errorf("hexadecimal mantissa requires a 'p' exponent")
		ok = false
	}

	yylex := string(s.segment())

	// suffixes
	switch s.ch {
	case 'B':
		kind = BYTE_LITERAL
	case 'H':
		kind = SHORT_LITERAL
	case 'L':
		kind = LONG_LITERAL
	case 'F':
		kind = FLOAT_LITERAL
	case 'D':
		kind = DOUBLE_LITERAL
	case 'U':
		s.nextch()
		switch s.ch {
		case 'B':
			kind = UNSIGNED_BYTE_LITERAL
		case 'H':
			kind = UNSIGNED_SHORT_LITERAL
		case 'L':
			kind = UNSIGNED_LONG_LITERAL
		default:
			kind = UNSIGNED_INT_LITERAL
		}
	default:
		if kind != FLOAT_LITERAL {
			kind = INT_LITERAL
		}
	}

	if kind != INT_LITERAL && kind != UNSIGNED_INT_LITERAL && !(kind == FLOAT_LITERAL && s.ch != 'F') {
		s.nextch()
	}

	if kind != FLOAT_LITERAL && kind != DOUBLE_LITERAL && invalid >= 0 && ok {
		s.errorf(fmt.Sprintf("invalid digit in %s literal", baseName(base)))
		ok = false
	}

	*s.tok = yySymType{line: s.tok.line, column: s.tok.column, lineText: s.tok.lineText}
	switch kind {
	case INT_LITERAL:
		parsedInt, err := s.numberSignedParse(yylex, base, 32)
		if err != nil {
			s.errorf("invalid int literal: " + yylex)
		}
		s.tok.i32 = int32(parsedInt)
	case FLOAT_LITERAL:
		parsedFloat, err := strconv.ParseFloat(yylex, 32)
		if err != nil {
			s.errorf("invalid float literal: " + yylex)
		}
		s.tok.f32 = float32(parsedFloat)
	case DOUBLE_LITERAL:
		parsedFloat, err := strconv.ParseFloat(yylex, 64)
		if err != nil {
			s.errorf("invalid double literal: " + yylex)
		}
		s.tok.f64 = parsedFloat
	case SHORT_LITERAL:
		parsedInt, err := s.numberSignedParse(yylex, base, 16)
		if err != nil {
			s.errorf("invalid short literal: " + yylex)
		}
		s.tok.i16 = int16(parsedInt)
	case LONG_LITERAL:
		parsedInt, err := s.numberSignedParse(yylex, base, 64)
		if err != nil {
			s.errorf("invalid long literal: " + yylex)
		}
		s.tok.i64 = parsedInt
	case BYTE_LITERAL:
		parsedUint, err := strconv.ParseUint(yylex, base, 8)
		if err != nil {
			s.errorf("invalid byte literal: " + yylex)
		}
		// A byte literal above 127 wraps to a negative i8, as int8 of it did.
		if parsedUint <= math.MaxInt8 {
			s.tok.i8 = int8(parsedUint)
		} else {
			s.tok.i8 = int8(int(parsedUint) - 1<<8)
		}
	case UNSIGNED_INT_LITERAL:
		parsedUint, err := strconv.ParseUint(yylex, base, 32)
		if err != nil {
			s.errorf("invalid unsigned int literal: " + yylex)
		}
		s.tok.ui32 = uint32(parsedUint)
	case UNSIGNED_BYTE_LITERAL:
		parsedUint, err := strconv.ParseUint(yylex, base, 8)
		if err != nil {
			s.errorf("invalid unsigned byte literal: " + yylex)
		}
		s.tok.ui8 = uint8(parsedUint)
	case UNSIGNED_LONG_LITERAL:
		parsedUint, err := strconv.ParseUint(yylex, base, 64)
		if err != nil {
			s.errorf("invalid unsigned long literal: " + yylex)
		}
		s.tok.ui64 = parsedUint
	case UNSIGNED_SHORT_LITERAL:
		parsedUint, err := strconv.ParseUint(yylex, base, 16)
		if err != nil {
			s.errorf("invalid unsigned short literal: " + yylex)
		}
		s.tok.ui16 = uint16(parsedUint)
	}
	s.tok.yys = kind
	s.nlsemi = true

	//s.bad = !ok // correct s.bad
}

func baseName(base int) string {
	switch base {
	case 2:
		return "binary"
	case 8:
		return "octal"
	case 10:
		return "decimal"
	case 16:
		return "hexadecimal"
	}
	return "base " + strconv.Itoa(base)
}

// fullComment reads a /* */ comment and reports whether it holds a newline.
func (s *Lexer) fullComment() bool {
	newline := false
	for s.ch >= 0 {
		for s.ch == '*' {
			s.nextch()
			if s.ch == '/' {
				s.nextch()
				return newline
			}
		}
		if s.ch == '\n' {
			newline = true
		}
		s.nextch()
	}
	s.errorf("comment not terminated")
	return newline
}

func (s *Lexer) lineComment() {
	// don't consume '\n' - needed for nlsemi logic
	for s.ch >= 0 && s.ch != '\n' {
		s.nextch()
	}
}

// rawString reads a raw string literal. As Go, its value drops the carriage
// returns (https://go.dev/ref/spec#String_literals).
func (s *Lexer) rawString() {
	s.stop()
	s.nextch()
	s.start()
	for {
		if s.ch == '`' {
			s.tok.tok = strings.ReplaceAll(string(s.segment()), "\r", "")
			s.nextch()
			break
		}
		if s.ch < 0 {
			s.errh(s.tok.line, s.tok.column, "string not terminated")
			break
		}
		s.nextch()
	}

	s.tok.yys = STRING_LITERAL
	s.nlsemi = true
}

// stdString reads an interpreted string literal, whose escapes follow
// https://go.dev/ref/spec#Rune_literals.
func (s *Lexer) stdString() {
	valid := true
	s.nextch()

	for {
		if s.ch == '"' {
			s.nextch()
			break
		}
		if s.ch == '\\' {
			s.nextch()
			if !s.escape('"') {
				valid = false
			}
			continue
		}
		if s.ch == '\n' {
			// As Go, end the literal at the newline and go on with the next line.
			s.errh(s.tok.line, s.tok.column, "newline in string")
			s.tok.yys = STRING_LITERAL
			s.nlsemi = true
			return
		}
		if s.ch < 0 {
			s.errh(s.tok.line, s.tok.column, "string not terminated")
			// Unquote would only report the same string again.
			s.tok.yys = STRING_LITERAL
			s.nlsemi = true
			return
		}
		s.nextch()
	}

	s.tok.yys = STRING_LITERAL
	s.nlsemi = true
	if !valid {
		// The escape is reported, and Unquote would only report it again.
		s.tok.tok = ""
		return
	}
	var err error
	s.tok.tok, err = strconv.Unquote(string(s.segment()))
	if err != nil {
		s.errorf("invalid string literal: " + err.Error())
	}
}

// escape reads the escape after a backslash as the Go scanner does, quote
// being the quote of the literal, and reports whether it is valid.
func (s *Lexer) escape(quote rune) bool {
	var n int
	var base, max uint32

	switch s.ch {
	case quote, 'a', 'b', 'f', 'n', 'r', 't', 'v', '\\':
		s.nextch()
		return true
	case '0', '1', '2', '3', '4', '5', '6', '7':
		n, base, max = 3, 8, 255
	case 'x':
		s.nextch()
		n, base, max = 2, 16, 255
	case 'u':
		s.nextch()
		n, base, max = 4, 16, unicode.MaxRune
	case 'U':
		s.nextch()
		n, base, max = 8, 16, unicode.MaxRune
	default:
		if s.ch < 0 {
			return true // complain in caller about EOF
		}
		s.errorf("unknown escape")
		return false
	}

	var x uint32
	for i := n; i > 0; i-- {
		if s.ch < 0 {
			return true // complain in caller about EOF
		}
		d := base
		if runeDecimal(s.ch) {
			d = uint32(s.ch) - '0'
		} else if 'a' <= lower(s.ch) && lower(s.ch) <= 'f' {
			d = uint32(lower(s.ch)) - 'a' + 10
		}
		if d >= base {
			s.errorf(fmt.Sprintf("invalid character %q in %s escape", s.ch, baseName(int(base))))
			return false
		}
		x = x*base + d
		s.nextch()
	}

	if x > max && base == 8 {
		s.errorf(fmt.Sprintf("octal escape value %d > 255", x))
		return false
	}

	if x > max || 0xD800 <= x && x < 0xE000 /* surrogate range */ {
		s.errorf(fmt.Sprintf("escape is invalid Unicode code point %#U", x))
		return false
	}

	return true
}

// numberSignedParse parses a signed literal of bitCount bits. The lexer reads
// the digits without the sign, so the magnitude of the lowest value, such as
// 2147483648 for i32, is accepted only after a unary minus, where it becomes
// that lowest value and the negation keeps it.
func (s *Lexer) numberSignedParse(text string, base int, bitCount int) (int64, error) {
	parsedInt, err := strconv.ParseInt(text, base, bitCount)
	if err == nil || !s.numberNegated() {
		return parsedInt, err
	}
	magnitude, magnitudeErr := strconv.ParseUint(text, base, 64)
	if magnitudeErr != nil || magnitude != uint64(1)<<(bitCount-1) {
		return parsedInt, err
	}
	return -int64(magnitude-1) - 1, nil
}

// numberNegated reports whether the number being read follows a unary minus,
// a minus that does not follow an operand.
func (s *Lexer) numberNegated() bool {
	if s.tokenKindLast != SUB_OP {
		return false
	}
	switch s.tokenKindBeforeLast {
	case IDENTIFIER, RPAREN, RBRACK, RBRACE, INC_OP, DEC_OP, STRING_LITERAL, BOOLEAN_LITERAL,
		BYTE_LITERAL, SHORT_LITERAL, INT_LITERAL, LONG_LITERAL,
		UNSIGNED_BYTE_LITERAL, UNSIGNED_SHORT_LITERAL, UNSIGNED_INT_LITERAL, UNSIGNED_LONG_LITERAL,
		FLOAT_LITERAL, DOUBLE_LITERAL:
		return false
	}
	return true
}

// tokenClear zeroes tok for the next token. Lex copies tok into the parser's
// value before the next token, so the storage is reused, not allocated.
func (s *Lexer) tokenClear() {
	if s.tok == nil {
		s.tok = &yySymType{}
		return
	}
	*s.tok = yySymType{}
}
