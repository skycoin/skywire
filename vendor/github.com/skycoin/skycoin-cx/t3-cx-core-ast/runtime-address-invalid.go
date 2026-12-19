package ast

// RuntimeAddressInvalid is the value of a str or pointer read outside
// program memory, which only a damaged state or image can hold.
type RuntimeAddressInvalid struct{}

func (RuntimeAddressInvalid) Error() string {
	return "address outside program memory"
}
