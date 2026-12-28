//go:build windows

// Package skyenv pkg/skyenv/skyenv_windows_test.go c0-com-env
package skyenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstallFolderOf(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "skywire.exe")
	if got := installFolderOf(exe); got != installFolderDefault {
		t.Errorf("a program outside of an install uses %s", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "skywire-autoconfig.bat"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := installFolderOf(exe); got != filepath.ToSlash(dir) {
		t.Errorf("an install in %s uses %s", dir, got)
	}
}
