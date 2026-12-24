//go:build windows || plan9

package shell

import "github.com/0magnet/u-root/pkg/ls"

// fileOwnerUnknown is false here, where u-root names the owner as text and
// has no mark for a file without one.
func fileOwnerUnknown(ls.FileInfo) bool {
	return false
}
