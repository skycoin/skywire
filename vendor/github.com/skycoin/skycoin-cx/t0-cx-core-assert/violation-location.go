// VIOLATION HOST-148: E, names the Go line and stack of a failed check, no program sees them.

package assert

import (
	"runtime"
	"strconv"
)

// violationLocation is the file:line that called the exported check. An
// exported check calls it directly.
func violationLocation() string {
	_, file, line, ok := runtime.Caller(2)
	if !ok {
		return "unknown location"
	}
	return file + ":" + strconv.Itoa(line)
}

// goroutineStack is the stack of the calling goroutine. debug.Stack does the
// same but brings fmt.
func goroutineStack() string {
	buffer := make([]byte, 1<<16)
	return string(buffer[:runtime.Stack(buffer, false)])
}
