//go:build !noregexp

package regexp

// regexpPoolFull is the runtime error of a new expression when LibraryPool
// has no room for it.
type regexpPoolFull struct{}

func (regexpPoolFull) Error() string {
	return "the regexp expression pool is full"
}
