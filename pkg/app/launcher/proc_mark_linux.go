//go:build linux

// Package launcher pkg/app/launcher/proc_mark_linux.go c2-vis-appsvc
package launcher

import (
	"bytes"
	"fmt"
	"os"
	"strings"
)

// procStartMark identifies the process that has pid now by its start, so a reused pid is told
// apart. It is empty when there is no such process.
func procStartMark(pid int) string {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	// Field 22 is the start time since boot (proc_pid_stat(5)). The name in field 2 may hold
	// spaces, so count from its closing parenthesis.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 20 {
		return ""
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return fields[19]
	}
	return fields[19] + "@" + strings.TrimSpace(string(boot))
}
