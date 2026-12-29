package runstate

// LibraryState is the state struct of one system library in one run, with the
// managers of its objects.
type LibraryState interface {
	// LibraryStateRelease releases every object of the state.
	LibraryStateRelease()
}
