package partialparsing

// lexerToken is the kind and position of a token the lexer read.
type lexerToken struct {
	lexerTokenKind   int
	lexerTokenLine   int
	lexerTokenColumn int
}
