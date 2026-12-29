package cx

import (
	"fmt"
	"io"
	"time"

	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
)

// runStateProfilePrint writes one line for each state that the run entered.
func runStateProfilePrint(output io.Writer, state *runstate.CxRunState) {
	profile := state.CxRunStateProfileOf()
	for code := runstate.CxRunStateCode(0); code < runstate.CxRunStateCodeCount; code++ {
		entryCount, nanoseconds := profile.CxRunStateProfileRead(code)
		if entryCount == 0 {
			continue
		}
		fmt.Fprintf(output, "run %s : %d times, %.3fms\n", runstate.CxRunStateCodeNameOf(code), entryCount, float64(nanoseconds)/float64(time.Millisecond)) //nolint:errcheck // a lost profile line does not stop the run
	}
}
