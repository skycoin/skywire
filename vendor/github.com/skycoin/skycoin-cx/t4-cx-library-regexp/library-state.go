//go:build !noregexp

package regexp

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// LibraryState is the state of the regexp library in one run, see D139 on
// #412. LibraryPool interns every expression the program compiles, and
// LibraryCompiledMng holds the compiled form of each.
type LibraryState struct {
	LibraryPool        stringpool.StringPool
	LibraryCompiledMng CompiledMng
}

// LibraryStateRelease drops every expression and its compiled form.
func (state *LibraryState) LibraryStateRelease() {
	*state = LibraryState{}
}
