package ast

// RuntimeTypeUnknown is the value of an operand of a type the opcode does
// not handle, which only a damaged state or image can hold.
type RuntimeTypeUnknown struct{}

func (RuntimeTypeUnknown) Error() string {
	return "type is not known"
}
