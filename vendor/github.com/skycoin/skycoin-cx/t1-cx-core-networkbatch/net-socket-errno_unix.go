//go:build unix

// VIOLATION HOST-047: N, the socket error numbers of the host. It moves to cx-host.

package networkbatch

import "syscall"

// The errno values netErrorOf reads.
var (
	netErrnoRefused      error = syscall.ECONNREFUSED
	netErrnoReset        error = syscall.ECONNRESET
	netErrnoBrokenPipe   error = syscall.EPIPE
	netErrnoAddressInUse error = syscall.EADDRINUSE
)
