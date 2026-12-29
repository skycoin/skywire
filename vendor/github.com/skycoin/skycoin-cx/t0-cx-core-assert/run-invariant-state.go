package assert

// RunInvariantState is the part of the state of a run that its checks belong
// to, see docs/RunState.md. RunInvariantStateFailure is the first check that
// failed, nil while the run is sound.
type RunInvariantState struct {
	RunInvariantStateFailure *RunInvariantFailure
}
