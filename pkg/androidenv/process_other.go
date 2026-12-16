//go:build !android

package androidenv

// PidfdOff does nothing off Android; see process_android.go.
func PidfdOff() {}

// PathDefaultSet does nothing off Android; see process_android.go.
func PathDefaultSet() {}
