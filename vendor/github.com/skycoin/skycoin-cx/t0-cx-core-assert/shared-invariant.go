// Package assert holds the two checks of docs/RunState.md. RunInvariantTrue
// belongs to one run and ends only that run. SharedInvariantTrue is for what
// no run can cause and ends the process. It imports no fmt, which is too
// large for cx-core-image.
package assert

import "os"

// ExitCode is the exit status of a failed check. It equals
// CXInternalError in t0-cx-core-valuetypes, which this tier 0 package cannot import.
const ExitCode = 3

// SharedInvariantTrue ends the process when condition is false, such as for a
// damaged table all runs share. A program or its input must not be able to
// cause it. Every use needs a reason in assert-allowlist.txt.
// VIOLATION HOST-003: P, ends the process and all runs in it, only for what no run can cause.
func SharedInvariantTrue(condition bool, violationText ViolationText) {
	if !condition {
		os.Stderr.WriteString("assert failed: shared invariant violated at " + violationLocation() + ": " + string(violationText) + "\n\n" + goroutineStack()) //nolint:errcheck // the process ends next
		os.Exit(ExitCode)
	}
}
