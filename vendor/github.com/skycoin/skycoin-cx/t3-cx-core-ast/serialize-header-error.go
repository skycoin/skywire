package ast

// serializeHeaderError is a header this cx cannot load.
type serializeHeaderError struct {
	serializeHeaderErrorFailure  serializeFailure
	serializeHeaderErrorOperands []interface{}
}

func (header serializeHeaderError) Error() string {
	return string(serializeFailureText(header.serializeHeaderErrorFailure, serializeNameNone, header.serializeHeaderErrorOperands))
}
