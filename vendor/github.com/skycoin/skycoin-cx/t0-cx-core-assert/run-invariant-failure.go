package assert

// RunInvariantFailure says which check of a run failed.
type RunInvariantFailure struct {
	RunInvariantFailureText     ViolationText
	RunInvariantFailureLocation string
	RunInvariantFailureStack    string
}

// Error names the check and its place.
func (failure *RunInvariantFailure) Error() string {
	return "assert failed: run invariant violated at " + failure.RunInvariantFailureLocation + ": " + string(failure.RunInvariantFailureText)
}
