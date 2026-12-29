//go:build windows

// VIOLATION HOST-048: N, the socket error numbers of the host. It moves to cx-host.

package networkbatch

import "syscall"

// The Winsock error numbers netErrorOf reads, see
// https://learn.microsoft.com/en-us/windows/win32/winsock/windows-sockets-error-codes-2
var (
	netErrnoRefused      error = syscall.Errno(10061)
	netErrnoReset        error = syscall.Errno(10054)
	netErrnoBrokenPipe   error = syscall.Errno(10053)
	netErrnoAddressInUse error = syscall.Errno(10048)
)
