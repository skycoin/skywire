package ast

// RuntimeFunctionValueNil is the value of a call of a function value that
// holds no function, f(x) for a variable f never assigned (skycoin-cx#895).
type RuntimeFunctionValueNil struct{}

func (RuntimeFunctionValueNil) Error() string {
	return "runtime error: call of a nil function value"
}
