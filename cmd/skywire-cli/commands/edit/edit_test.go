package cliedit

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSaveFileKeepsMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveFile(p, "new"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p) //nolint:gosec
	if err != nil || string(got) != "new" {
		t.Fatalf("%q, %v", got, err)
	}
	if runtime.GOOS == "windows" {
		return // Windows has no owner, group and other bits.
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("mode %v, %v", fi.Mode(), err)
	}
}
