package output

// Mode is how the prints of a run reach the terminal, chosen once before
// the run.
type Mode uint8

const (
	// ModeBatch writes the output when the buffer fills, at an explicit
	// flush and at the end of the run. The program decides when else.
	ModeBatch Mode = iota
	// ModeInstant writes every print as it happens.
	ModeInstant
	// ModeThread queues every print in a ring that a second thread writes,
	// so a print does not wait for the terminal.
	ModeThread
	// ModeCount is one past the last mode.
	ModeCount
)

// ModeByName returns the mode named modeNameRequested.
func ModeByName(modeNameRequested ModeName) (Mode, bool) {
	for mode, modeName := range ModeNames {
		if modeName == modeNameRequested {
			return Mode(mode), true
		}
	}
	return ModeBatch, false
}
