package partialparsing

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
