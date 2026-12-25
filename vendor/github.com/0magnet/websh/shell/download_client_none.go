//go:build noinstall

package shell

// DownloadClient is unused: the noinstall tag leaves out install, and with it
// net/http and TLS.
type DownloadClient = func()
