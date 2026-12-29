//go:build js

// VIOLATION HOST-046: N, the socket error numbers of the host. It moves to cx-host.

package networkbatch

import "syscall"

// The errno values netErrorOf reads. The page network of net-socket-open_js.go
// returns them, Go's js/wasm network returns none.
var (
	netErrnoRefused      error = syscall.ECONNREFUSED
	netErrnoReset        error = syscall.ECONNRESET
	netErrnoBrokenPipe   error = syscall.EPIPE
	netErrnoAddressInUse error = syscall.EADDRINUSE
)
