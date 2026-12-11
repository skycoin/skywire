package parsing

// compileTimeIfBranch is one branch of an #if: the tokens of its condition,
// none for #else, and its braces.
type compileTimeIfBranch struct {
	branchCondition [2]int
	branchOpen      int
	branchClose     int
}
