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
// may execute. The app-add RPCs must not be able to register one.
func ValidBinaryName(name string) bool {
	if name == "" || filepath.IsAbs(name) {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == ".." {
			return false
		}
	}
	return true
}
