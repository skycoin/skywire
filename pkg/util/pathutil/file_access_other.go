//go:build !windows

// Package pathutil pkg/util/pathutil/file_access_other.go c0-com-util
package pathutil

import "os"

// FileRestrict lets only the owner open the file or socket at path.
func FileRestrict(path string) error { return os.Chmod(path, 0o600) }
