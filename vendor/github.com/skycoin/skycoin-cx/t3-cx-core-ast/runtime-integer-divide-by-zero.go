package ast

// RuntimeIntegerDivideByZero is the value of an integer division or
// modulo by zero, which prints as the Go runtime error did.
type RuntimeIntegerDivideByZero struct{}

func (RuntimeIntegerDivideByZero) Error() string {
	return "runtime error: integer divide by zero"
}
