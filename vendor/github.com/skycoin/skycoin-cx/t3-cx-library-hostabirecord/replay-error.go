package hostabirecord

// replayError is why a record cannot be replayed or how a run differs from it.
type replayError string

func (replayErrorText replayError) Error() string {
	return string(replayErrorText)
}
