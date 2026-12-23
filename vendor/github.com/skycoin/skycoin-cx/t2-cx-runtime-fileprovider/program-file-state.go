package fileprovider

import (
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-library-filetable"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-runtime-sandbox"
)

// ProgramFileState is what the file library keeps for one program run, its
// open files and its file log. The old loop, vm and the provider of a program
// share one. The zero value is ready to use.
type ProgramFileState struct {
	ProgramFileStateTable filetable.FileTable
	ProgramFileStateLog   sandbox.FileLog
}
