//go:build !nocxos && (!cxcore || cxcorelibraryfile)

// VIOLATION HOST-093: H, the machine holds the open files and the file log. It moves to cx-host.

package vm

import (
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
	fileprovider "github.com/skycoin/skycoin-cx/t2-cx-core-fileprovider"
)

// MachineFileState is the open files and the file log of one program run.
type MachineFileState = fileprovider.ProgramFileState

// machineFileLog returns the file log of the program, nil without one.
func (machine *Machine) machineFileLog() *sandbox.FileLog {
	if machine.MachineFiles == nil {
		return nil
	}
	return &machine.MachineFiles.ProgramFileStateLog
}

// machineFilesSet gives machine, which runs an image of a program, the open
// files and the file log of that program. Its provider keeps no backing, so
// the image reaches the open handles and no path.
func (machine *Machine) machineFilesSet(files *MachineFileState) {
	machine.MachineFiles = files
	if provider, found := machine.MachineHostProvider.(*fileprovider.FileSystemProvider); found {
		provider.FileSystemProviderFiles = files
	}
}
