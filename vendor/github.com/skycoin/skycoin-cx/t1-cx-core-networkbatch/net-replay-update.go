package networkbatch

// netReplayUpdate is one update of a loaded record.
type netReplayUpdate struct {
	updateClock int64
	updateFirst int
	updateCount int
}
