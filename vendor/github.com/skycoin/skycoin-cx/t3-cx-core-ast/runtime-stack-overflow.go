package ast

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
)

// RuntimeStackOverflow is the value of a call that does not fit the stack.
type RuntimeStackOverflow struct{}

func (RuntimeStackOverflow) Error() string {
	return opcodetable.StackOverflowError
}
