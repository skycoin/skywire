//go:build windows

// Package launcher pkg/app/launcher/proc_mark_windows.go c2-vis-appsvc
package launcher

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// procStartMark identifies the process that has pid now by its start, so a reused pid is told
// apart. It is empty when there is no such process.
func procStartMark(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid)) //nolint:gosec
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h) //nolint:errcheck
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return ""
	}
	return strconv.FormatInt(created.Nanoseconds(), 10)
}
