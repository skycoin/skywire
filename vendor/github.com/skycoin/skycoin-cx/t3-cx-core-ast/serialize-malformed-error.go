package ast

// serializeMalformedError is a malformed serialized program, a failure with
// its name and operands. Error builds the text only when it is printed.
type serializeMalformedError struct {
	serializeMalformedErrorFailure  serializeFailure
	serializeMalformedErrorName     serializeName
	serializeMalformedErrorOperands []interface{}
}

func (malformed serializeMalformedError) Error() string {
	return "serialized program is malformed: " + string(serializeFailureText(malformed.serializeMalformedErrorFailure, malformed.serializeMalformedErrorName, malformed.serializeMalformedErrorOperands))
}
