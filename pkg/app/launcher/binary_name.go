// Package launcher pkg/app/launcher/binary_name.go c2-vis-appsvc
package launcher

import (
	"path/filepath"
	"strings"
)

// ValidBinaryName reports whether name is a binary the launcher may
// register for an app. The launch path is
// filepath.Join(lc.BinPath, name) (launcher.go ProcConfig
// BinaryLoc), so a name carrying ".." or an absolute path resolves
// outside bin_path and runs a binary from anywhere the visor's user
// may execute. The app-add RPCs must not be able to register one. A
// leading slash counts as absolute on every platform: on Windows it
// would join inside bin_path, but it names a drive root all the same
// and reads as one.
func ValidBinaryName(name string) bool {
	name = filepath.ToSlash(name)
	if name == "" || filepath.IsAbs(name) || strings.HasPrefix(name, "/") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}
