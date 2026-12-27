//go:build !linux && !windows && !js

// Package launcher pkg/app/launcher/proc_mark_other.go c2-vis-appsvc
package launcher

import (
	"os/exec"
	"strconv"
	"strings"
)

// procStartMark identifies the process that has pid now by its start, so a reused pid is told
// apart. It is empty when there is no such process.
func procStartMark(pid int) string {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(out)), "_")
}
