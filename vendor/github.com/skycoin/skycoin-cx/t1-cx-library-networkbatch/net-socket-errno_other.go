//go:build !unix && !windows && !js

package networkbatch

// wasip1 has no error numbers to read, and errors.Is never
// matches a nil target.
var netErrnoRefused, netErrnoReset, netErrnoBrokenPipe, netErrnoAddressInUse error
