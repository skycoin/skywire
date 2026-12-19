package parsing

// constToken is one token of a source, as constDeclarationsExpand reads it.
type constToken struct {
	constTokenText  string
	constTokenStart int
	constTokenEnd   int
	// constTokenNewline is set on a newline, which may end a spec.
	constTokenNewline bool
}

// constTokenSpace is the space between two tokens of a value: the source
// text between them when it is blank, or one space.
func constTokenSpace(before constToken, after constToken) string {
	if after.constTokenStart == before.constTokenEnd {
		return ""
	}
	return " "
}
