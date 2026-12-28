//go:build !unix && !windows

// Package pathutil pkg/util/pathutil/file_owner_other.go c0-com-util
package pathutil

import "os"

func fileOwnerCopy(string, string, os.FileInfo) error { return nil }
