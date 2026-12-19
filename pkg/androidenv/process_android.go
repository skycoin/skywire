//go:build android

// Package androidenv pkg/androidenv/process_android.go c0-com-util
package androidenv

import (
	"errors"
	"os"
	_ "unsafe" // for go:linkname
)

// osCheckPidfdOnce is the os package's cached check of whether pidfd works,
// which os.StartProcess and os.FindProcess run first.
//
//go:linkname osCheckPidfdOnce os.checkPidfdOnce
var osCheckPidfdOnce func() error

// errPidfdOff is the answer PidfdOff gives the os package.
var errPidfdOff = errors.New("androidenv: pidfd is off on android")

// PidfdOff makes the os package wait for children without pidfd. Its check
// calls pidfd_open, which seccomp kills before Android 12, and Go's SIGSYS
// guard for it (https://go.dev/issue/69065) does not hold in a c-shared app
// library, where Go leaves SIGSYS to the host. Call it before any exec.
func PidfdOff() {
	osCheckPidfdOnce = func() error { return errPidfdOff }
}

// pathAndroid is the PATH of Android's shell without the /sbin folders an
// app may not read.
const pathAndroid = "/product/bin:/apex/com.android.runtime/bin:/system/bin:/system/xbin:/odm/bin:/vendor/bin:/vendor/xbin"

// PathDefaultSet gives an app process, which starts with no PATH, the PATH
// of Android's shell, so commands run by name.
func PathDefaultSet() {
	if os.Getenv("PATH") == "" {
		_ = os.Setenv("PATH", pathAndroid) //nolint:errcheck // a process env write does not fail
	}
}
