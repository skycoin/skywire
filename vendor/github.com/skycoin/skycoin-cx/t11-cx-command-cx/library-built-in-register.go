package cx

import (
	"fmt"
	"os"
	"sync"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-extension"
	"github.com/skycoin/skycoin-cx/t5-cx-library-gostd"
)

// VIOLATION: state outside a value passed in. Owner: t11-cx-command-cx; the
// libraries register once per process, before the first run.
var libraryBuiltInRegisterOnce sync.Once

// libraryBuiltInRegister registers the libraries of skycoin-cx that are Go
// modules of their own: the bound Go standard library, and in a browser
// sys/js.
func libraryBuiltInRegister() {
	libraryBuiltInRegisterOnce.Do(func() {
		for _, library := range append([]extension.Library{gostd.Library()}, libraryPlatformLibraries()...) {
			if err := extension.LibraryRegister(library); err != nil {
				fmt.Fprintf(os.Stderr, "cx: %s\n", err)
				os.Exit(valuetypes.CXInternalError)
			}
		}
	})
}
