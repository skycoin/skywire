//go:build cxcore && !cxcorelibrarynet

package programrun

import (
	// GCREACH: t3-cx-core-ast owns the heap and the GC roots. Only the net library
	// of the program is set here, see docs/GarbageCollector.md.
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// executorNetRunStart does nothing in a core built without
// cxcorelibrarynet, which refuses a program that uses the net library.
func executorNetRunStart(*ast.CXProgram) error {
	return nil
}

// executorNetRunStop does nothing in a core built without cxcorelibrarynet.
func executorNetRunStop(*ast.CXProgram) {}
