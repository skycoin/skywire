//go:build !unix

// Package dmsgscp pkg/dmsg/dmsgscp/partial_file_other.go c3-vis-pty
package dmsgscp

import "os"

func ownerCopy(*os.File, os.FileInfo) error { return nil }
