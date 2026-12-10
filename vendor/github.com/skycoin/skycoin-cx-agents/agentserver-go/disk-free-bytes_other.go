//go:build !linux && !darwin

package agentserver

// diskFreeBytes is -1 on a system where the server does not read the free
// space.
func diskFreeBytes(string) int64 {
	return -1
}
