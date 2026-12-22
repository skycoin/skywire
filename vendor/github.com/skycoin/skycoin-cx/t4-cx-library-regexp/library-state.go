//go:build !noregexp

package regexp

import (
	"sync"

	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// LibraryState is the state of the regexp library, its one global,
// see D139 on #412. LibraryPool interns every expression a program
// compiles, and LibraryCompiledMng holds the compiled form of each.
// LibraryMutex guards both, as programs run at the same time share them.
type LibraryState struct {
	LibraryMutex       sync.Mutex
	LibraryPool        stringpool.StringPool
	LibraryCompiledMng CompiledMng
}
