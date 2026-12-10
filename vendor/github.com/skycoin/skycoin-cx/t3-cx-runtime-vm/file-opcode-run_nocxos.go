//go:build nocxos || (cxcore && !cxcorelibraryfile)

package vm

import (
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// machineHostProviderDefault gives no provider in a build without the file
// library.
func machineHostProviderDefault() hostcommand.Provider {
	return nil
}

// fileOpcodeRun does nothing in a build without the file library, which
// refuses a program that uses it before it runs (decision D119).
func (machine *Machine) fileOpcodeRun(op ir.Opcode, memory []byte, offset uint32) Stop {
	return stopSlow
}
