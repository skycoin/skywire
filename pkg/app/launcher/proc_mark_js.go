//go:build js

// Package launcher pkg/app/launcher/proc_mark_js.go c2-vis-appsvc
package launcher

// procStartMark is empty, as a browser has no processes.
func procStartMark(int) string { return "" }
