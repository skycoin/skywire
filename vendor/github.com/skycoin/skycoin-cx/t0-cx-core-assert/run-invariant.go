package assert

// RunInvariantTrue ends the run of run when condition is false. It records the
// failure in run and unwinds to the RunInvariantCatch of the run. Other runs
// of the process go on. run is never nil.
func RunInvariantTrue(run *RunInvariantState, condition bool, violationText ViolationText) {
	if !condition {
		failure := &RunInvariantFailure{violationText, violationLocation(), goroutineStack()}
		if run.RunInvariantStateFailure == nil {
			run.RunInvariantStateFailure = failure
		}
		panic(failure)
	}
}

// RunInvariantCatch is deferred at the edge of a run, where nothing of the run
// is on the stack above it. It gives failed the failed check. Any other panic
// goes on.
func RunInvariantCatch(failed func(failure *RunInvariantFailure)) {
	switch raised := recover().(type) {
	case nil:
	case *RunInvariantFailure:
		failed(raised)
	default:
		panic(raised)
	}
}
