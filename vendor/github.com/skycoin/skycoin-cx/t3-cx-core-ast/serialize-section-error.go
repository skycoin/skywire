package ast

// serializeSectionError is the failure err inside a section.
type serializeSectionError struct {
	serializeSectionErrorName  serializeName
	serializeSectionErrorCause error
}

func (section serializeSectionError) Error() string {
	return string(serializeNameTexts[section.serializeSectionErrorName]) + " section: " + section.serializeSectionErrorCause.Error()
}

func (section serializeSectionError) Unwrap() error {
	return section.serializeSectionErrorCause
}
