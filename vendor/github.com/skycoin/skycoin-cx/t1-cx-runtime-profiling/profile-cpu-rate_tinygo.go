//go:build tinygo

// VIOLATION HOST-056: P, starts the CPU profile of the process. It moves to cx-host.

package profiling

import (
	"io"
	"runtime/pprof"
)

// profilingCPUStartAtRate ignores rate, as TinyGo has no CPU profiler.
func profilingCPUStartAtRate(f io.Writer, rate int) error {
	return pprof.StartCPUProfile(f)
}
