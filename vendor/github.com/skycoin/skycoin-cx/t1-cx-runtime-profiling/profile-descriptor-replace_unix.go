//go:build unix && !linux && !solaris && !tinygo

// VIOLATION HOST-058: P, replaces a file descriptor of the process. It moves to cx-host.

package profiling

import "syscall"

// profilingDescriptorReplace makes descriptor target a copy of source.
func profilingDescriptorReplace(source int, target int) error {
	return syscall.Dup2(source, target)
}
