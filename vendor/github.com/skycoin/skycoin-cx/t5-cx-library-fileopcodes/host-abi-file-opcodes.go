//go:build !nocxos

package fileopcodes

import (
	hostabi "github.com/skycoin/skycoin-cx/t1-cx-core-hostabi"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	hostabiopcodes "github.com/skycoin/skycoin-cx/t4-cx-library-hostabiopcodes"
)

// The file commands of the host ABI, docs/CxHostAbi.md. They belong to the
// library file, so what allows os.Open allows them.

func OpHostAbiFileOpenRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileOpenRead, inputs, outputs)
}

func OpHostAbiFileOpenWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileOpenWrite, inputs, outputs)
}

func OpHostAbiFileOpenAppend(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileOpenAppend, inputs, outputs)
}

func OpHostAbiFileCreate(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileCreate, inputs, outputs)
}

func OpHostAbiFileClose(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileClose, inputs, outputs)
}

func OpHostAbiFileBytesRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileBytesRead, inputs, outputs)
}

func OpHostAbiFileBytesWrite(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileBytesWrite, inputs, outputs)
}

func OpHostAbiFileSizeRead(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileSizeRead, inputs, outputs)
}

func OpHostAbiFileRemove(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	hostabiopcodes.HostAbiCommandRun(prgrm, hostabi.CommandTypeFileRemove, inputs, outputs)
}
