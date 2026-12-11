package cipherstate

// HashStateTableFull is the runtime error of a new state when every state
// is taken.
type HashStateTableFull struct{}

func (HashStateTableFull) Error() string {
	return "cipher hash state table is full, it holds 64"
}
