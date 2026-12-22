//go:build cxcore && !cxcorelibrarynet

package vm

// MachineNetState is empty in a core built without cxcorelibrarynet, which
// links no socket code.
type MachineNetState = struct{}
