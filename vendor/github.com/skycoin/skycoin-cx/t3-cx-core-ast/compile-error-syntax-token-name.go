package ast

// compileErrorSyntaxTokens names the parser tokens in syntax errors as the
// source spells them. A token that is not listed is named in lower case,
// which is how the keywords are spelled.
// compileErrorSyntaxTokenName is a token as goyacc names it, such as
// IDENTIFIER.
type compileErrorSyntaxTokenName string
