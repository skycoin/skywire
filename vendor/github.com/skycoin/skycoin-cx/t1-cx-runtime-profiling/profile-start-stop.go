// VIOLATION HOST-059: P, reads the clock, writes profiles, ends the process and keeps its state per process. It
// moves to cx-host.

package profiling

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/pprof"
	"sync"
	"time"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
	filelog "github.com/skycoin/skycoin-cx/t0-cx-runtime-filelog"
)

// VIOLATION: state outside State. Owner: t1-cx-runtime-profiling; moves to ConfigMng in phase 2.
var DebugProfile bool

// VIOLATION: state outside State. Owner: t1-cx-runtime-profiling; moves to ConfigMng in phase 2.
var DebugProfileRate int

// VIOLATION: state outside State. Owner: t1-cx-runtime-profiling; moves to ProfileMng in phase 1.
var profiles = make(map[ProfileStageName]int64)

// VIOLATION: state outside State. Owner: t1-cx-runtime-profiling; moves to ProfileMng in phase 1.
// pprof runs one CPU profile at a time, this stops it.
var stopCPU func() error

// profilingCPULock guards stopCPU and the start and stop of the CPU profile,
// as programs that run at the same time may each start one.
// VIOLATION: state outside State. Owner: t1-cx-runtime-profiling; pprof has one CPU profile per process.
var profilingCPULock sync.Mutex

// errCPUProfileRunning refuses a CPU profile while another one runs.
var errCPUProfileRunning = errors.New("cpu profiling already in use")

// ProfileStageName names a stage of cx that a profile times, such as parse
// or one source file.
type ProfileStageName string

// ProfileStart starts timing stage.
func ProfileStart(stage ProfileStageName) {
	if DebugProfile {
		profiles[stage] = time.Now().UnixNano()
	}
}

// ProfileStop prints the time since ProfileStart of stage.
func ProfileStop(stage ProfileStageName) {
	if DebugProfile {
		t := time.Now().UnixNano()
		deltaTime := t - profiles[stage]
		fmt.Printf("%s : %dms\n", stage, deltaTime/(int64(time.Millisecond)))
	}
}

// CPUProfileStart writes a CPU profile to <argv0>_<stage>_cpu.pprof at
// profRate samples per second. A rate of 0 does nothing. The returned
// function stops the profile and closes the file.
func CPUProfileStart(stage ProfileStageName, profRate int) (stop func() error, err error) {
	if profRate == 0 {
		return func() error { return nil }, nil
	}
	profileFile, err := hostpath.ProfileFileNew(fmt.Sprintf("%s_%s_cpu.pprof", os.Args[0], stage))
	if err != nil {
		return nil, fmt.Errorf("create CPU profile: %w", err)
	}
	return CPUProfileStartFile(profileFile, profRate)
}

// CPUProfileStartFile is CPUProfileStart writing to profileFile.
func CPUProfileStartFile(profileFile hostpath.ProfileFile, profRate int) (stop func() error, err error) {
	if profRate == 0 {
		return func() error { return nil }, nil
	}

	f, err := filelog.Create(profileFile.Path())
	if err != nil {
		return nil, fmt.Errorf("create CPU profile: %w", err)
	}
	stop, err = CPUProfileStartOnFile(f, profRate)
	if err != nil {
		return nil, fmt.Errorf("start CPU profile: %w", err)
	}
	return stop, nil
}

// CPUProfileStartOnFile is CPUProfileStart writing to f at a nonzero profRate.
// It closes f on stop or failure, and returns the error of pprof unwrapped.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func CPUProfileStartOnFile(f io.WriteCloser, profRate int) (stop func() error, err error) {
	profilingCPULock.Lock()
	defer profilingCPULock.Unlock()
	if stopCPU != nil {
		f.Close()
		return nil, errCPUProfileRunning
	}
	if err := profilingCPUStartAtRate(f, profRate); err != nil {
		f.Close()
		return nil, err
	}

	stopped := false
	stop = func() error {
		profilingCPULock.Lock()
		defer profilingCPULock.Unlock()
		if stopped {
			return nil
		}
		stopped = true
		stopCPU = nil
		pprof.StopCPUProfile()
		return f.Close()
	}
	stopCPU = stop
	return stop, nil
}

// DumpMemProfile writes a heap profile to <argv0>_<stage>_mem.pprof.
func DumpMemProfile(stage ProfileStageName) (err error) {
	profileFile, err := hostpath.ProfileFileNew(fmt.Sprintf("%s_%s_mem.pprof", os.Args[0], stage))
	if err != nil {
		return fmt.Errorf("create MEM profile: %w", err)
	}
	f, err := filelog.Create(profileFile.Path())
	if err != nil {
		return fmt.Errorf("create MEM profile: %w", err)
	}

	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()

	runtime.GC()
	if err = pprof.WriteHeapProfile(f); err != nil {
		return fmt.Errorf("write MEM profile: %w", err)
	}

	return nil
}

// CleanupAndExit stops a running CPU profile and exits with exitCode.
func CleanupAndExit(exitCode int) {
	if stopCPU != nil {
		if err := stopCPU(); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	os.Exit(exitCode)
}
