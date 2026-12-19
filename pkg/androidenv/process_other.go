//go:build !android

// Package androidenv pkg/androidenv/process_other.go c0-com-util
package androidenv

// PidfdOff does nothing off Android; see process_android.go.
func PidfdOff() {}

// PathDefaultSet does nothing off Android; see process_android.go.
func PathDefaultSet() {}
