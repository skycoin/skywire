//go:build tinygo

package profiling

import (
	"io"
	"runtime/pprof"
)

// profilingCPUStartAtRate ignores rate, as TinyGo has no CPU profiler.
func profilingCPUStartAtRate(f io.Writer, rate int) error {
	return pprof.StartCPUProfile(f)
}
