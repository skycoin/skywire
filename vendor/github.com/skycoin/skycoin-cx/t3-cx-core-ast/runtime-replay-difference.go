package ast

// RuntimeReplayDifference is a runtime error of a replay whose program asked
// for something that its record does not hold.
type RuntimeReplayDifference interface {
	RuntimeErrorReplayDifference()
}
