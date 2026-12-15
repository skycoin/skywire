//go:build unix

package androidenv

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDetect(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	none := func(string) bool { return false }
	prop := func(p string) bool { return p == buildPropPath }

	for _, tc := range []struct {
		name   string
		goos   string
		getenv func(string) string
		exists func(string) bool
		want   bool
	}{
		{"android build", "android", env(nil), none, true},
		{"plain linux", "linux", env(nil), none, false},
		{"termux ANDROID_ROOT", "linux", env(map[string]string{"ANDROID_ROOT": "/system"}), none, true},
		{"termux ANDROID_DATA", "linux", env(map[string]string{"ANDROID_DATA": "/data"}), none, true},
		{"build.prop", "linux", env(nil), prop, true},
		{"darwin with env", "darwin", env(map[string]string{"ANDROID_ROOT": "/system"}), prop, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := detect(tc.goos, tc.getenv, tc.exists); got != tc.want {
				t.Errorf("detect = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLookPathByMode(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	write := func(path string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dirA, "tool"), 0o644) // not executable, skipped
	write(filepath.Join(dirB, "tool"), 0o755)
	if err := os.Mkdir(filepath.Join(dirA, "dir"), 0o750); err != nil {
		t.Fatal(err)
	}
	pathList := dirA + string(filepath.ListSeparator) + dirB

	got, err := lookPathByMode("tool", pathList)
	if err != nil || got != filepath.Join(dirB, "tool") {
		t.Errorf("lookPathByMode(tool) = %q, %v; want %q", got, err, filepath.Join(dirB, "tool"))
	}
	if _, err := lookPathByMode("dir", pathList); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("lookPathByMode(dir) error = %v, want ErrNotFound", err)
	}
	if _, err := lookPathByMode("missing", pathList); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("lookPathByMode(missing) error = %v, want ErrNotFound", err)
	}
	abs := filepath.Join(dirB, "tool")
	if got, err := lookPathByMode(abs, ""); err != nil || got != abs {
		t.Errorf("lookPathByMode(abs) = %q, %v", got, err)
	}
	if _, err := lookPathByMode(filepath.Join(dirA, "tool"), ""); err == nil {
		t.Error("lookPathByMode of a non-executable path succeeded")
	}
}

// TestLookPathMatchesExec checks that the Android lookup agrees with
// exec.LookPath on this host.
func TestLookPathMatchesExec(t *testing.T) {
	want, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	got, err := lookPathByMode("sh", os.Getenv("PATH"))
	if err != nil || got != want {
		t.Errorf("lookPathByMode(sh) = %q, %v; exec.LookPath = %q", got, err, want)
	}
}
