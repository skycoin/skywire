//go:build !nocxos

package cx

import (
	hosttrace "github.com/skycoin/skycoin-cx/t1-cx-runtime-hosttrace"
	fileopcodes "github.com/skycoin/skycoin-cx/t5-cx-library-fileopcodes"
)

func traceProgramRunSinkSet(sink hosttrace.TraceSink) {
	fileopcodes.OsprocLibrary.OsprocLibraryTraceSink = sink
}
