package ast

// NativeNameFound is a cached lookup, the entry found or none, and the
// generation of the index it was found in.
type NativeNameFound struct {
	NativeNameFoundEntry      NativeNameEntry
	NativeNameFoundOk         bool
	NativeNameFoundGeneration uint32
}
