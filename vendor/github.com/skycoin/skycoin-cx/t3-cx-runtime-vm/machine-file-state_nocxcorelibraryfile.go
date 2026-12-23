//go:build nocxos || (cxcore && !cxcorelibraryfile)

package vm

// MachineFileState is empty in a build without the file library.
type MachineFileState = struct{}

// machineFilesSet does nothing in a build without the file library.
func (machine *Machine) machineFilesSet(files *MachineFileState) {}
