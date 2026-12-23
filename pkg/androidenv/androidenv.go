// Package androidenv pkg/androidenv/androidenv.go c0-com-util
//
// Detects a linux build running on Android, as in Termux, and works around
// the system calls Android's seccomp policy kills there.
package androidenv

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// buildPropPath is the file every Android system image carries.
const buildPropPath = "/system/build.prop"

var (
	detectedOnce sync.Once
	detected     bool
)

// Detected reports whether the process runs on Android: a GOOS=android
// build, or a linux build started on an Android device.
func Detected() bool {
	detectedOnce.Do(func() {
		detected = detect(runtime.GOOS, os.Getenv, fileExists)
	})
	return detected
}

// AppSandboxed reports whether the process runs on Android without root, as
// in Termux. Android then allows it neither a tun device nor a FUSE mount.
func AppSandboxed() bool {
	return Detected() && os.Geteuid() != 0
}

func detect(goos string, getenv func(string) string, exists func(string) bool) bool {
	if goos == "android" {
		return true
	}
	if goos != "linux" {
		return false
	}
	if getenv("ANDROID_ROOT") != "" || getenv("ANDROID_DATA") != "" {
		return true
	}
	return exists(buildPropPath)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// LookPath is exec.LookPath, except on Android, where it checks the mode bits
// from os.Stat instead. A linux build of exec.LookPath calls faccessat2, which
// Android's seccomp policy kills with SIGSYS (https://go.dev/issue/60125).
// Bare names passed to exec.Command go through exec.LookPath as well, so
// resolve them here first.
func LookPath(file string) (string, error) {
	if !Detected() {
		return exec.LookPath(file)
	}
	return lookPathByMode(file, os.Getenv("PATH"))
}

func lookPathByMode(file, pathList string) (string, error) {
	if strings.Contains(file, "/") {
		if err := executableByMode(file); err != nil {
			return "", &exec.Error{Name: file, Err: err}
		}
		return file, nil
	}
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			dir = "."
		}
		path := filepath.Join(dir, file)
		if executableByMode(path) == nil {
			if !filepath.IsAbs(path) {
				return path, &exec.Error{Name: file, Err: exec.ErrDot}
			}
			return path, nil
		}
	}
	return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
}

func executableByMode(path string) error {
	info, err := os.Stat(path) //nolint:gosec // a PATH entry, as exec.LookPath stats
	if err != nil {
		return err
	}
	mode := info.Mode()
	if mode.IsDir() {
		return errors.New("is a directory")
	}
	if mode&0o111 == 0 {
		return fs.ErrPermission
	}
	return nil
}
