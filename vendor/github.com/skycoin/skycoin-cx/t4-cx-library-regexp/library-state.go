//go:build !noregexp

package regexp

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// LibraryState is the state of the regexp library, its one global,
// see D139 on #412. LibraryPool interns every expression a program
// compiles, and LibraryCompiledMng holds the compiled form of each.
type LibraryState struct {
	LibraryPool        stringpool.StringPool
	LibraryCompiledMng CompiledMng
}
