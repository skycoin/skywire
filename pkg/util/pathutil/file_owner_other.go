//go:build !unix

// Package pathutil pkg/util/pathutil/file_owner_other.go c0-com-util
package pathutil

import "os"

func fileOwnerCopy(string, os.FileInfo) error { return nil }
