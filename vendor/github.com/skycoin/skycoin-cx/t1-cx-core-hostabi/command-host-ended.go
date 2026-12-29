package hostabi

// CommandHostEnded is the runtime error of a program its CommandHost ended,
// such as a replay whose record differs. vm.StopDescriptions holds this text.
type CommandHostEnded struct{}

func (CommandHostEnded) Error() string {
	return "the program differs from the host ABI record it replays"
}

// RuntimeErrorReplayDifference makes it an ast.RuntimeReplayDifference.
func (CommandHostEnded) RuntimeErrorReplayDifference() {}
