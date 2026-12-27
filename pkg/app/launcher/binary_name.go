// Package launcher pkg/app/launcher/binary_name.go c2-vis-appsvc
package launcher

import (
	"path/filepath"
	"strings"
)

// ValidBinaryName reports whether name may be registered. ".." or an absolute path, a
// leading slash included, would run a binary outside bin_path.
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
